package e2e

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/network"
	"github.com/testcontainers/testcontainers-go/wait"
)

const (
	// e2eRequiredEnv makes missing Docker a hard failure instead of a skip.
	e2eRequiredEnv = "E2E_REQUIRED"

	postgresImage    = "postgres:16.5-alpine"
	supertokensImage = "registry.supertokens.io/supertokens/supertokens-postgresql:latest"
	blazeImage       = "samply/blaze:latest"
	redisImage       = "redis:7-alpine"

	postgresUser     = "supertokens"
	postgresPassword = "supertokens"
	postgresDatabase = "supertokens"

	// coreAPIKey satisfies the SuperTokens core minimum length (20 chars).
	coreAPIKey = "e2e-supertokens-api-key-min-20-chars"

	postgresAlias    = "e2e-postgres"
	supertokensAlias = "e2e-supertokens"
	blazeAlias       = "e2e-blaze"
	redisAlias       = "e2e-redis"

	postgresStartup    = 2 * time.Minute
	supertokensStartup = 4 * time.Minute
	blazeStartup       = 4 * time.Minute
	stackStartup       = 10 * time.Minute
)

// stack is the running service fabric the journeys talk to.
type stack struct {
	network     *testcontainers.DockerNetwork
	containers  []testcontainers.Container
	coreURL     string
	coreAPIKey  string
	fhirURL     string
	redisHost   string
	redisPort   string
	postgresDSN string
}

var (
	liveStack *stack
	liveApp   *appProcess
)

// TestMain boots the container stack and the real binary once for the package,
// then tears both down. It skips live journeys when Docker is unavailable
// unless E2E_REQUIRED=1 turns that into a failure.
func TestMain(m *testing.M) {
	if !dockerAvailable() {
		if os.Getenv(e2eRequiredEnv) == "1" {
			fmt.Fprintln(os.Stderr, "e2e: Docker is required (E2E_REQUIRED=1) but not available")
			os.Exit(1)
		}
		fmt.Fprintln(os.Stderr, "e2e: Docker is not available; skipping live journeys (set E2E_REQUIRED=1 to fail instead)")
		os.Exit(m.Run())
	}

	ctx, cancel := context.WithTimeout(context.Background(), stackStartup)

	started := time.Now()
	s, err := startStack(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "e2e: start stack: %v\n", err)
		cancel()
		os.Exit(1)
	}
	liveStack = s

	app, err := startApp(ctx, s)
	if err != nil {
		s.close()
		fmt.Fprintf(os.Stderr, "e2e: start app: %v\n", err)
		cancel()
		os.Exit(1)
	}
	liveApp = app

	fmt.Fprintf(os.Stderr, "e2e: stack up in %s: postgres=%s supertokens=%s blaze=%s redis=%s app=%s\n",
		time.Since(started).Round(time.Millisecond),
		s.postgresDSN, s.coreURL, s.fhirURL,
		fmt.Sprintf("%s:%s", s.redisHost, s.redisPort), app.baseURL)

	code := m.Run()

	app.stop()
	s.close()
	cancel()
	os.Exit(code)
}

// dockerAvailable reports whether a usable Docker CLI/daemon is present.
func dockerAvailable() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", "info")
	cmd.Stdout = nil
	cmd.Stderr = nil
	return cmd.Run() == nil
}

// requireStack returns the live stack or skips the current test with a clear
// message when Docker was unavailable at TestMain time.
func requireStack(t *testing.T) *stack {
	t.Helper()
	if liveStack == nil {
		t.Skip("e2e: stack not started (Docker unavailable); set E2E_REQUIRED=1 to fail instead")
	}
	return liveStack
}

// requireApp returns the running binary handle or skips like requireStack.
func requireApp(t *testing.T) *appProcess {
	t.Helper()
	if liveApp == nil {
		t.Skip("e2e: app not started (Docker unavailable); set E2E_REQUIRED=1 to fail instead")
	}
	return liveApp
}

// startStack creates the shared network and every dependency container, all on
// dynamic host ports.
func startStack(ctx context.Context) (*stack, error) {
	netw, err := network.New(ctx)
	if err != nil {
		return nil, fmt.Errorf("create network: %w", err)
	}
	s := &stack{network: netw}
	ok := false
	defer func() {
		if !ok {
			s.close()
		}
	}()

	postgres, err := testcontainers.Run(ctx, postgresImage,
		network.WithNetwork([]string{postgresAlias}, netw),
		testcontainers.WithEnv(map[string]string{
			"POSTGRES_USER":     postgresUser,
			"POSTGRES_PASSWORD": postgresPassword,
			"POSTGRES_DB":       postgresDatabase,
		}),
		testcontainers.WithExposedPorts("5432/tcp"),
		testcontainers.WithWaitStrategy(wait.ForLog("database system is ready to accept connections").
			WithOccurrence(2).WithStartupTimeout(postgresStartup)),
	)
	if err != nil {
		return nil, fmt.Errorf("start postgres: %w", err)
	}
	s.containers = append(s.containers, postgres)

	core, err := testcontainers.Run(ctx, supertokensImage,
		network.WithNetwork([]string{supertokensAlias}, netw),
		testcontainers.WithEnv(map[string]string{
			"POSTGRESQL_CONNECTION_URI": fmt.Sprintf("postgresql://%s:%s@%s:5432/%s",
				postgresUser, postgresPassword, postgresAlias, postgresDatabase),
			"API_KEYS": coreAPIKey,
		}),
		testcontainers.WithExposedPorts("3567/tcp"),
		testcontainers.WithWaitStrategy(wait.ForHTTP("/hello").WithPort("3567/tcp").
			WithStartupTimeout(supertokensStartup)),
	)
	if err != nil {
		return nil, fmt.Errorf("start supertokens core: %w", err)
	}
	s.containers = append(s.containers, core)

	blaze, err := testcontainers.Run(ctx, blazeImage,
		network.WithNetwork([]string{blazeAlias}, netw),
		testcontainers.WithEnv(map[string]string{
			"BASE_URL":     "http://" + blazeAlias + ":8080",
			"CONTEXT_PATH": "/fhir",
		}),
		testcontainers.WithExposedPorts("8080/tcp"),
		testcontainers.WithWaitStrategy(wait.ForHTTP("/fhir/metadata").WithPort("8080/tcp").
			WithStartupTimeout(blazeStartup)),
	)
	if err != nil {
		return nil, fmt.Errorf("start blaze: %w", err)
	}
	s.containers = append(s.containers, blaze)

	redis, err := testcontainers.Run(ctx, redisImage,
		network.WithNetwork([]string{redisAlias}, netw),
		testcontainers.WithExposedPorts("6379/tcp"),
		testcontainers.WithWaitStrategy(wait.ForListeningPort("6379/tcp").
			WithStartupTimeout(time.Minute)),
	)
	if err != nil {
		return nil, fmt.Errorf("start redis: %w", err)
	}
	s.containers = append(s.containers, redis)

	if s.coreURL, err = containerURL(ctx, core, "3567/tcp"); err != nil {
		return nil, fmt.Errorf("core endpoint: %w", err)
	}
	if s.fhirURL, err = containerURL(ctx, blaze, "8080/tcp"); err != nil {
		return nil, fmt.Errorf("blaze endpoint: %w", err)
	}
	if s.redisHost, s.redisPort, err = containerHostPort(ctx, redis, "6379/tcp"); err != nil {
		return nil, fmt.Errorf("redis endpoint: %w", err)
	}
	s.coreAPIKey = coreAPIKey
	s.postgresDSN = fmt.Sprintf("postgresql://%s:%s@%s:5432/%s",
		postgresUser, postgresPassword, postgresAlias, postgresDatabase)
	if s.fhirURL != "" {
		s.fhirURL += "/fhir/"
	}
	ok = true
	return s, nil
}

// containerURL builds the host-facing base URL of an exposed container port.
func containerURL(ctx context.Context, c testcontainers.Container, port string) (string, error) {
	host, portValue, err := containerHostPort(ctx, c, port)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("http://%s:%s", host, portValue), nil
}

// containerHostPort resolves the dynamically mapped host and port.
func containerHostPort(ctx context.Context, c testcontainers.Container, port string) (string, string, error) {
	host, err := c.Host(ctx)
	if err != nil {
		return "", "", err
	}
	mapped, err := c.MappedPort(ctx, port)
	if err != nil {
		return "", "", err
	}
	return host, fmt.Sprintf("%d", mapped.Num()), nil
}

// close terminates the containers and removes the network, ignoring errors
// during teardown.
func (s *stack) close() {
	if s == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	for i := len(s.containers) - 1; i >= 0; i-- {
		_ = s.containers[i].Terminate(ctx)
	}
	if s.network != nil {
		_ = s.network.Remove(ctx)
	}
}

// TestAppHealth asserts the built binary answers the liveness probe on the
// dynamic port the stack chose.
func TestAppHealth(t *testing.T) {
	requireStack(t)
	app := requireApp(t)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	resp, err := app.request(ctx, http.MethodGet, "/health", nil, nil)
	if err != nil {
		t.Fatalf("GET /health: %v", err)
	}
	if resp.status != http.StatusOK {
		t.Fatalf("GET /health = %d, want 200; body: %s", resp.status, resp.body)
	}
}
