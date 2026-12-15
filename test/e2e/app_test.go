package e2e

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	// appStartup bounds how long the built binary may take to answer /health.
	appStartup = 4 * time.Minute
	// healthPath is the liveness probe exposed by the real router.
	healthPath = "/health"
	// appEnvMarkerPrefixes are stripped from the parent environment so a local
	// .env or shell export cannot leak into the e2e process.
	appEnvPrefixApp        = "APP_"
	appEnvPrefixSupertoken = "SUPERTOKEN_"
	appEnvPrefixRedis      = "REDIS_"
	appEnvPrefixLogger     = "LOGGER_"
)

// appProcess is the real binary built once and shared by the journeys.
type appProcess struct {
	baseURL string
	cmd     *exec.Cmd
	done    chan error
	logPath string
	logFile *os.File
	client  *http.Client
}

// httpResult is a captured HTTP response.
type httpResult struct {
	status int
	header http.Header
	body   []byte
}

// repoRoot resolves the repository root from the test working directory
// (<repo>/test/e2e).
func repoRoot() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return filepath.Abs(filepath.Join(wd, "..", ".."))
}

// startApp builds ./cmd/http once into a temp dir and runs it against the stack.
func startApp(ctx context.Context, s *stack) (*appProcess, error) {
	root, err := repoRoot()
	if err != nil {
		return nil, fmt.Errorf("resolve repo root: %w", err)
	}
	workDir, err := os.MkdirTemp("", "konsulin-e2e-app-")
	if err != nil {
		return nil, fmt.Errorf("create work dir: %w", err)
	}
	binPath := filepath.Join(workDir, "konsulin-api")

	build := exec.CommandContext(ctx, "go", "build", "-o", binPath, "./cmd/http")
	build.Dir = root
	build.Env = os.Environ()
	if out, buildErr := build.CombinedOutput(); buildErr != nil {
		_ = os.RemoveAll(workDir)
		return nil, fmt.Errorf("go build ./cmd/http: %w: %s", buildErr, tail(string(out)))
	}

	port, err := freePort()
	if err != nil {
		_ = os.RemoveAll(workDir)
		return nil, fmt.Errorf("pick port: %w", err)
	}
	logPath := filepath.Join(workDir, "app.log")
	logFile, err := os.Create(logPath)
	if err != nil {
		_ = os.RemoveAll(workDir)
		return nil, fmt.Errorf("create log: %w", err)
	}

	cmd := exec.Command(binPath)
	cmd.Dir = workDir
	cmd.Env = appEnv(s, root, port, workDir)
	cmd.Stdout = logFile
	cmd.Stderr = logFile

	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		_ = os.RemoveAll(workDir)
		return nil, fmt.Errorf("start app: %w", err)
	}

	app := &appProcess{
		baseURL: fmt.Sprintf("http://127.0.0.1:%d", port),
		cmd:     cmd,
		done:    make(chan error, 1),
		logPath: logPath,
		logFile: logFile,
		client:  &http.Client{Timeout: 90 * time.Second},
	}
	go func() { app.done <- cmd.Wait() }()

	if err := app.waitHealthy(ctx); err != nil {
		app.stop()
		return nil, fmt.Errorf("%w\n--- app log ---\n%s", err, app.logTail())
	}
	return app, nil
}

// waitHealthy polls GET /health until it returns 200 or the process dies.
func (a *appProcess) waitHealthy(ctx context.Context) error {
	deadline := time.Now().Add(appStartup)
	for time.Now().Before(deadline) {
		select {
		case waitErr := <-a.done:
			return fmt.Errorf("app exited before becoming healthy: %v", waitErr)
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		resp, err := a.request(ctx, http.MethodGet, healthPath, nil, nil)
		if err == nil && resp.status == http.StatusOK {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return errors.New("app did not answer /health before the startup deadline")
}

// stop terminates the app with SIGTERM, escalating to SIGKILL, then closes the
// log file.
func (a *appProcess) stop() {
	if a == nil || a.cmd == nil || a.cmd.Process == nil {
		return
	}
	_ = a.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-a.done:
	case <-time.After(20 * time.Second):
		_ = a.cmd.Process.Kill()
		select {
		case <-a.done:
		case <-time.After(5 * time.Second):
		}
	}
	if a.logFile != nil {
		_ = a.logFile.Close()
	}
}

// logTail returns the tail of the app log for failure messages.
func (a *appProcess) logTail() string {
	if a.logPath == "" {
		return ""
	}
	data, err := os.ReadFile(a.logPath)
	if err != nil {
		return ""
	}
	return tail(string(data))
}

// request performs an HTTP call against the app and captures the response.
func (a *appProcess) request(ctx context.Context, method, path string, headers map[string]string, payload []byte) (*httpResult, error) {
	var body io.Reader
	if payload != nil {
		body = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.baseURL+path, body)
	if err != nil {
		return nil, err
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	return &httpResult{status: resp.StatusCode, header: resp.Header.Clone(), body: data}, nil
}

// sessionHeaders builds the header-mode SuperTokens session headers.
func sessionHeaders(accessToken string) map[string]string {
	return map[string]string{
		"Authorization": "Bearer " + accessToken,
		"st-auth-mode":  "header",
		"Content-Type":  "application/json",
		"Accept":        "application/json",
	}
}

// appEnv builds the child environment the real config reader expects.
func appEnv(s *stack, root string, port int, workDir string) []string {
	overrides := map[string]string{
		"APP_ENV":                           "local",
		"APP_ADDRESS":                       "127.0.0.1",
		"APP_PORT":                          strconv.Itoa(port),
		"APP_VERSION":                       "v1",
		"APP_TIMEZONE":                      "UTC",
		"APP_ENDPOINT_PREFIX":               "api",
		"APP_BASE_URL":                      fmt.Sprintf("http://127.0.0.1:%d/api/v1", port),
		"APP_FRONTEND_DOMAIN":               "http://localhost:3000",
		"APP_DATA_DIR":                      filepath.Join(workDir, "data"),
		"APP_RBAC_POLICY_PATH":              filepath.Join(root, "resources", "rbac_policy.csv"),
		"APP_FHIR_BASE_URL":                 s.fhirURL,
		"APP_GATEWAY_URL":                   "",
		"APP_PARTY_ID":                      "",
		"APP_JWT_SECRET":                    "e2e-jwt-secret",
		"APP_ORGANIZATION_NAME":             "Konsulin",
		"APP_SUPERTOKEN_KONSULIN_TENANT_ID": "public",
		"REDIS_HOST":                        s.redisHost,
		"REDIS_PORT":                        s.redisPort,
		"REDIS_PASSWORD":                    "",
		"SUPERTOKEN_CONNECTION_URI":         s.coreURL,
		"SUPERTOKEN_API_KEY":                s.coreAPIKey,
		"SUPERTOKEN_API_BASE_PATH":          "/auth",
		"SUPERTOKEN_WEBSITE_BASE_PATH":      "/auth",
		"SUPERTOKEN_APP_NAME":               "Konsulin",
		"SUPERTOKEN_API_DOMAIN":             "http://localhost:3000",
		"SUPERTOKEN_WEBSITE_DOMAIN":         "http://localhost:3000",
		"LOGGER_LEVEL":                      "info",
		"LOGGER_OUTPUT_FILE_NAME":           filepath.Join(workDir, "logger.log"),
		"LOGGER_OUTPUT_ERROR_FILE_NAME":     filepath.Join(workDir, "logger-error.log"),
	}

	env := make([]string, 0, len(os.Environ())+len(overrides))
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if _, replaced := overrides[key]; replaced {
			continue
		}
		if isLeakedAppKey(key) {
			continue
		}
		env = append(env, entry)
	}
	for key, value := range overrides {
		env = append(env, key+"="+value)
	}
	return env
}

// isLeakedAppKey reports whether an inherited variable belongs to the app
// configuration surface and must not leak into the e2e process.
func isLeakedAppKey(key string) bool {
	for _, prefix := range []string{
		appEnvPrefixApp,
		appEnvPrefixSupertoken,
		appEnvPrefixRedis,
		appEnvPrefixLogger,
	} {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}

// freePort asks the OS for an unused loopback port.
func freePort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer func() { _ = listener.Close() }()
	addr, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		return 0, errors.New("unexpected listener address type")
	}
	return addr.Port, nil
}

// tail returns the last few kilobytes of a log blob.
func tail(value string) string {
	const maxTailBytes = 4000
	if len(value) <= maxTailBytes {
		return value
	}
	return value[len(value)-maxTailBytes:]
}
