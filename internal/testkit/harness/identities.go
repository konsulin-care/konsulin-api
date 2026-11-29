package harness

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"

	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/testkit"
)

// Request is a request helper bound to one fake identity.
type Request struct {
	app      *App
	identity string
	headers  map[string]string
}

// As returns a request helper for the named registered identity. With no
// argument (or an empty name) it uses the Guest identity.
// Parameters: role is the identity name (one of the registered role names).
// Returns: the request helper.
func (a *App) As(role ...string) *Request {
	name := constvars.KonsulinRoleGuest
	if len(role) > 0 && role[0] != "" {
		name = role[0]
	}
	return &Request{app: a, identity: name}
}

// WithHeader returns a copy of the helper that sends an extra header.
// Parameters: key and value are the header pair to add.
// Returns: the new helper.
func (r *Request) WithHeader(key, value string) *Request {
	headers := make(map[string]string, len(r.headers)+1)
	for k, v := range r.headers {
		headers[k] = v
	}
	headers[key] = value
	return &Request{app: r.app, identity: r.identity, headers: headers}
}

// Do sends a request through the real router and decodes a JSON body.
// Parameters: method is the HTTP method, path the request target, body the
// optional request body (Content-Type is set to application/json when set).
// Returns: the status code, the response headers and the decoded body (nil
// when the body is empty or not JSON).
func (r *Request) Do(method, path string, body []byte) (int, http.Header, any) {
	status, header, raw := r.DoRaw(method, path, body)
	if len(raw) == 0 {
		return status, header, nil
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return status, header, string(raw)
	}
	return status, header, decoded
}

// DoRaw sends a request through the real router and returns the raw body.
// Parameters: method is the HTTP method, path the request target, body the
// optional request body.
// Returns: the status code, the response headers and the raw response body.
func (r *Request) DoRaw(method, path string, body []byte) (int, http.Header, []byte) {
	var reqBody *bytes.Reader
	if body != nil {
		reqBody = bytes.NewReader(body)
	}
	var req *http.Request
	if reqBody == nil {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = httptest.NewRequest(method, path, reqBody)
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set(testkit.IdentityHeader, r.identity)
	for key, value := range r.headers {
		req.Header.Set(key, value)
	}
	recorder := httptest.NewRecorder()
	r.app.Router.ServeHTTP(recorder, req)
	return recorder.Code, recorder.Header(), recorder.Body.Bytes()
}
