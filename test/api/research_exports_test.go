package api

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/controllers"
	"github.com/konsulin-care/konsulin-api/internal/app/delivery/http/routers"
	"github.com/konsulin-care/konsulin-api/internal/app/drivers/sqlite"
	"github.com/konsulin-care/konsulin-api/internal/app/services/core/research"
	"github.com/konsulin-care/konsulin-api/internal/testkit/harness"

	"github.com/go-chi/chi/v5"
	"github.com/konsulin-care/gateway-sdk-go/envelope"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

const (
	researchExportPostPath     = "/api/v1/federation/research/exports"
	researchExportDownloadPath = "/api/v1/federation/research/exports/downloads/%s"
	researchExportSelfParty    = "party-self"
	researchExportRequester    = "party-requester"
	researchExportStudy        = "study-1"
	researchExportMember       = "research.ndjson"
)

// researchExportTickets verifies a ticket's scope and consumes its jti once.
type researchExportTickets struct {
	used map[string]bool
}

func (v *researchExportTickets) VerifyTicket(_ context.Context, token, expectedScope string) error {
	claims, err := researchExportClaims(token)
	if err != nil {
		return err
	}
	if claims["scope"] != expectedScope {
		return errors.New("scope mismatch")
	}
	if v.used == nil {
		v.used = map[string]bool{}
	}
	if v.used[claims["jti"]] {
		return errors.New("jti replay")
	}
	v.used[claims["jti"]] = true
	return nil
}

type researchExportClaimSet map[string]string

func researchExportClaims(ticket string) (researchExportClaimSet, error) {
	parts := strings.Split(ticket, ".")
	if len(parts) != 3 {
		return researchExportClaimSet{}, errors.New("not a compact JWS")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return researchExportClaimSet{}, err
	}
	var claims researchExportClaimSet
	if err := json.Unmarshal(raw, &claims); err != nil {
		return researchExportClaimSet{}, err
	}
	return claims, nil
}

func researchExportTicket(t *testing.T, sub, scope, jti string) string {
	t.Helper()
	payload, err := json.Marshal(map[string]string{"sub": sub, "scope": scope, "jti": jti})
	require.NoError(t, err)
	return "eyJhbGciOiJFUzI1NiJ9." +
		base64.RawURLEncoding.EncodeToString(payload) + ".c2ln"
}

type researchExportStudies struct {
	byID map[string]map[string]any
}

func (s *researchExportStudies) GetStudy(_ context.Context, id string) (map[string]any, error) {
	study, ok := s.byID[id]
	if !ok {
		return nil, errors.New("study not found")
	}
	return study, nil
}

type researchExportRows struct {
	rows []sqlite.ResearchResource
}

func (r *researchExportRows) ListByStudy(_ context.Context, studyID string) ([]sqlite.ResearchResource, error) {
	out := make([]sqlite.ResearchResource, 0, len(r.rows))
	for _, row := range r.rows {
		if row.StudyID == studyID {
			out = append(out, row)
		}
	}
	return out, nil
}

type researchExportKeys struct {
	pubs map[string]*ecdh.PublicKey
	kids map[string]string
}

func (k *researchExportKeys) ResolveKey(_ context.Context, partyID string) (*ecdh.PublicKey, string, error) {
	pub, ok := k.pubs[partyID]
	if !ok {
		return nil, "", errors.New("party has no use:enc key")
	}
	return pub, k.kids[partyID], nil
}

type researchExportEnv struct {
	requester *ecdh.PrivateKey
	ownPub    *ecdh.PublicKey
	ownKid    string
}

// researchExportSeal seals a {study} request to the serving party.
func (e *researchExportEnv) seal(t *testing.T, study string) string {
	t.Helper()
	body, err := json.Marshal(map[string]string{"study": study})
	require.NoError(t, err)
	sealed, err := envelope.SealBound(body, e.ownKid, e.ownPub, envelope.Binding{
		From: researchExportRequester, To: researchExportSelfParty,
		Service: "research-export",
	})
	require.NoError(t, err)
	return sealed
}

// researchExportApp mounts the real router over a real exporter and fakes.
func researchExportApp(t *testing.T) (*harness.App, *researchExportEnv) {
	t.Helper()
	selfPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	require.NoError(t, err)
	reqPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	require.NoError(t, err)
	ownJWK, err := envelope.EncJWK(selfPriv.PublicKey())
	require.NoError(t, err)
	reqJWK, err := envelope.EncJWK(reqPriv.PublicKey())
	require.NoError(t, err)

	exporter := research.NewExporter(research.ExportDeps{
		Tickets: &researchExportTickets{},
		Studies: &researchExportStudies{byID: map[string]map[string]any{
			researchExportStudy: {
				"status": "active",
				"meta":   map[string]any{"tag": []any{map[string]any{"code": "publishable"}}},
			},
		}},
		Rows: &researchExportRows{rows: []sqlite.ResearchResource{
			{
				ID: "Observation/o-1", StudyID: researchExportStudy,
				Payload: `{"resourceType":"Observation","id":"o-1"}`,
			},
			{
				ID: "Condition/c-1", StudyID: researchExportStudy,
				Payload: `{"resourceType":"Condition","id":"c-1"}`,
			},
		}},
		Keys: &researchExportKeys{
			pubs: map[string]*ecdh.PublicKey{researchExportRequester: reqPriv.PublicKey()},
			kids: map[string]string{researchExportRequester: reqJWK.Kid},
		},
		EncPrivateKey: selfPriv,
		PartyID:       researchExportSelfParty,
		MaxBytes:      1 << 20,
	})

	app := harness.NewApp(t)
	ctrl := controllers.NewResearchController(zap.NewNop(), nil, nil, exporter)
	router := chi.NewRouter()
	routers.SetupRoutes(router, app.Config, zap.NewNop(), app.Middlewares, routers.Controllers{
		Research: ctrl,
		Gateway:  app.Gateway,
	})
	app.Router = router
	return app, &researchExportEnv{
		requester: reqPriv, ownPub: selfPriv.PublicKey(), ownKid: ownJWK.Kid,
	}
}

func researchExportReceive(t *testing.T, app *harness.App, env *researchExportEnv,
	ticket, study string,
) string {
	t.Helper()
	body, err := json.Marshal(map[string]string{"payload": env.seal(t, study)})
	require.NoError(t, err)
	status, _, decoded := app.As().WithHeader("Authorization", "Bearer "+ticket).
		Do(http.MethodPost, researchExportPostPath, body)
	require.Equal(t, http.StatusAccepted, status, "the export must be accepted, body: %v", decoded)
	envelopeMap, ok := decoded.(map[string]any)
	require.True(t, ok, "the receiver answers raw JSON, got: %v", decoded)
	token, _ := envelopeMap["token"].(string)
	require.NotEmpty(t, token, "the receiver must issue a download token")
	return token
}

func untarResearchExport(t *testing.T, archive []byte) string {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	require.NoError(t, err, "the download must be a gzip archive")
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(gz)
	hdr, err := tr.Next()
	require.NoError(t, err, "the archive must hold a member")
	assert.Equal(t, researchExportMember, hdr.Name, "the member must be the NDJSON file")
	body, err := io.ReadAll(tr)
	require.NoError(t, err)
	return string(body)
}

// TestResearchExportsContract covers the ticket-verified inbound export pair:
// a received export downloads once with its token, a reused or expired token is
// rejected, and an export without a matching consent ticket is refused.
func TestResearchExportsContract(t *testing.T) {
	t.Parallel()

	harness.Scenario(t,
		"the ticket-verified inbound export pair: a received export downloads once with its token, a reused or expired token is rejected, and an export without a matching consent ticket is refused",
		"a received export downloads once as a sealed archive that opens to the exported NDJSON rows | a reused or unknown token is rejected with an error envelope | an export without the subject's consent scope is refused with an error envelope")

	t.Run("a received export can be downloaded once with its token", func(t *testing.T) {
		t.Parallel()
		harness.Scenario(t, "a received export can be downloaded once with its token",
			"the first download answers 200 as application/jose | the archive opens under the requester key | the NDJSON carries the databank rows")
		app, env := researchExportApp(t)
		ticket := researchExportTicket(t, researchExportRequester,
			"export:"+researchExportStudy, "jti-once")

		token := researchExportReceive(t, app, env, ticket, researchExportStudy)
		status, header, raw := app.As().DoRaw(http.MethodGet,
			fmt.Sprintf(researchExportDownloadPath, token), nil)
		require.Equal(t, http.StatusOK, status, "the first download must succeed, body: %s", raw)
		assert.Equal(t, "application/jose", header.Get("Content-Type"),
			"the download is the raw sealed archive")

		opened, err := envelope.OpenBound(context.Background(), string(raw), env.requester,
			envelope.Expectations{
				From: researchExportSelfParty, To: researchExportRequester,
				Service: "research-export",
			}, nil, time.Now)
		require.NoError(t, err, "the archive must open under the requester key")
		ndjson := untarResearchExport(t, opened)
		assert.Contains(t, ndjson, `"id":"o-1"`, "the databank rows must be exported")
		assert.Contains(t, ndjson, `"id":"c-1"`)
	})

	t.Run("an expired or reused download token is rejected", func(t *testing.T) {
		t.Parallel()
		harness.Scenario(t, "an expired or reused download token is rejected",
			"the token works once with 200 | a reused token is rejected with 500 and an error envelope | an expired or unknown token is rejected with 500 and an error envelope")
		app, env := researchExportApp(t)
		ticket := researchExportTicket(t, researchExportRequester,
			"export:"+researchExportStudy, "jti-reuse")
		token := researchExportReceive(t, app, env, ticket, researchExportStudy)

		status, _, body := app.As().Do(http.MethodGet,
			fmt.Sprintf(researchExportDownloadPath, token), nil)
		require.Equal(t, http.StatusOK, status, "the token must work once, body: %v", body)

		// The token is consumed before serving, so reuse fails like expiry.
		status, _, body = app.As().Do(http.MethodGet,
			fmt.Sprintf(researchExportDownloadPath, token), nil)
		assert.Equal(t, http.StatusInternalServerError, status,
			"a reused token must be rejected, body: %v", body)
		assertErrorEnvelope(t, status, body)

		status, _, body = app.As().Do(http.MethodGet,
			fmt.Sprintf(researchExportDownloadPath, "expired-download-token"), nil)
		assert.Equal(t, http.StatusInternalServerError, status,
			"an expired or unknown token must be rejected, body: %v", body)
		assertErrorEnvelope(t, status, body)
	})

	t.Run("an export without consent for a subject is refused", func(t *testing.T) {
		t.Parallel()
		harness.Scenario(t, "an export without consent for a subject is refused",
			"a ticket without the subject's export consent scope is refused with 500 and an error envelope")
		app, env := researchExportApp(t)
		// A ticket without the subject's export consent scope is refused.
		ticket := researchExportTicket(t, researchExportRequester, "referral", "jti-no-consent")
		body, err := json.Marshal(map[string]string{"payload": env.seal(t, researchExportStudy)})
		require.NoError(t, err)

		status, _, decoded := app.As().WithHeader("Authorization", "Bearer "+ticket).
			Do(http.MethodPost, researchExportPostPath, body)
		assert.Equal(t, http.StatusInternalServerError, status,
			"an export without the subject's consent scope must be refused, body: %v", decoded)
		assertErrorEnvelope(t, status, decoded)
	})
}
