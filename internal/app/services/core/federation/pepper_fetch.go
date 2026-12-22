package federation

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/konsulin-care/konsulin-api/internal/app/contracts"
	"github.com/konsulin-care/konsulin-api/internal/pkg/utils"

	"go.uber.org/zap"
)

// pepperListingName is the free federation-pepper webhook listing every party
// fetches its sealed pepper through after enrollment (BK-PEPPER-001).
const pepperListingName = "federation-pepper"

// pepperFetchPollInterval is how often FetchPepperAfterEnrollment re-checks
// the enroller's enrolled status before running the fetch once.
const pepperFetchPollInterval = 25 * time.Millisecond

// pepperFetchMkdirMode is the directory mode used when APP_DATA_DIR does not
// exist yet — the same mode pepper.go's tests create it with.
const pepperFetchMkdirMode = 0o750

// pepperFetchFileMode is the sealed pepper file mode: read/write for the
// owner only (BK-PEPPER-001, ciphertext at rest).
const pepperFetchFileMode = 0o600

// EnsureSealedPepper performs the post-enrollment sealed pepper fetch
// (BK-PEPPER-001): when no sealed file exists at
// <APP_DATA_DIR>/federation-pepper.jwe it discovers the active webhook
// listings through the gateway ListingDirectory, and with exactly one
// federation-pepper listing invokes it through the mode-agnostic
// contracts.WebhookInvoker. A sync outcome with a 2xx provider status and a
// non-empty body stores res.Body verbatim with mode 0600 WITHOUT opening it
// (the provider seals with plain envelope.Seal and pepper.go opens it with
// envelope.Open). An existing sealed file prevents any fetch; zero or multiple
// listings, an async outcome, a non-2xx status, an empty body, or any
// discovery/invoke error log a warning and keep the APP_PEPPER fallback —
// nothing else is ever written to disk.
// Parameters: ctx bounds the discovery and invoke calls; directory reads the
// gateway listing set (may be nil, then the fetch is skipped); hooks is the
// mode-agnostic invoker (may be nil, then the fetch is skipped); logger
// reports the outcome and tolerates nil.
// Returns nothing; never panics, never logs reply or file contents.
func EnsureSealedPepper(ctx context.Context, directory contracts.ListingDirectory, hooks contracts.WebhookInvoker, logger *zap.Logger) {
	if logger == nil {
		logger = zap.NewNop()
	}
	dataDir := utils.GetEnvString("APP_DATA_DIR", "./data")
	path := filepath.Join(dataDir, pepperFileName)
	if !sealedPepperAbsent(path, logger) {
		return
	}
	if directory == nil || hooks == nil {
		logger.Warn("federation: gateway listing directory or webhook invoker missing, keeping APP_PEPPER fallback")
		return
	}
	target, ok := uniquePepperListing(ctx, directory, logger)
	if !ok {
		return
	}
	body, ok := invokePepper(ctx, hooks, target, logger)
	if !ok {
		return
	}
	storeSealedPepper(dataDir, path, body, logger)
}

// sealedPepperAbsent reports whether no sealed pepper file exists at path. A
// present file prevents any fetch; an unexpected stat failure logs a warning
// and also skips the fetch.
func sealedPepperAbsent(path string, logger *zap.Logger) bool {
	_, err := os.Stat(path)
	if err == nil {
		return false
	}
	if !errors.Is(err, fs.ErrNotExist) {
		logger.Warn("federation: sealed pepper presence check failed, keeping APP_PEPPER fallback", zap.Error(err))
		return false
	}
	return true
}

// uniquePepperListing discovers the active listings and returns the single
// federation-pepper row, warning when discovery fails or the count is not one.
func uniquePepperListing(ctx context.Context, directory contracts.ListingDirectory, logger *zap.Logger) (contracts.Listing, bool) {
	listings, err := directory.ListWebhookListings(ctx)
	if err != nil {
		logger.Warn("federation: webhook listing discovery failed, keeping APP_PEPPER fallback", zap.Error(err))
		return contracts.Listing{}, false
	}
	var matches []contracts.Listing
	for _, listed := range listings {
		if listed.Name == pepperListingName {
			matches = append(matches, listed)
		}
	}
	if len(matches) != 1 {
		logger.Warn("federation: expected exactly one federation-pepper listing, keeping APP_PEPPER fallback",
			zap.Int("found", len(matches)))
		return contracts.Listing{}, false
	}
	return matches[0], true
}

// invokePepper invokes the listing and returns the raw sync body only for a
// 2xx sync outcome with a non-empty body. Every other outcome logs a warning.
func invokePepper(ctx context.Context, hooks contracts.WebhookInvoker, target contracts.Listing, logger *zap.Logger) ([]byte, bool) {
	res, err := hooks.Invoke(ctx, target.ProviderPartyID, target.Name, "", []byte("{}"))
	if err != nil {
		logger.Warn("federation: federation-pepper invoke failed, keeping APP_PEPPER fallback", zap.Error(err))
		return nil, false
	}
	if res == nil {
		logger.Warn("federation: federation-pepper invoke returned no result, keeping APP_PEPPER fallback")
		return nil, false
	}
	if res.Mode != "sync" {
		logger.Warn("federation: federation-pepper invoke did not return a sync outcome, keeping APP_PEPPER fallback",
			zap.String("mode", res.Mode))
		return nil, false
	}
	if res.Status < 200 || res.Status > 299 {
		logger.Warn("federation: federation-pepper provider status is not 2xx, keeping APP_PEPPER fallback",
			zap.Int("status", res.Status))
		return nil, false
	}
	if len(res.Body) == 0 {
		logger.Warn("federation: federation-pepper sync returned an empty reply, keeping APP_PEPPER fallback")
		return nil, false
	}
	return res.Body, true
}

// storeSealedPepper writes body verbatim to path with mode 0600, creating
// dataDir when missing and warning when any write step fails.
func storeSealedPepper(dataDir, path string, body []byte, logger *zap.Logger) {
	if err := os.MkdirAll(dataDir, pepperFetchMkdirMode); err != nil {
		logger.Warn("federation: create APP_DATA_DIR for sealed pepper failed, keeping APP_PEPPER fallback", zap.Error(err))
		return
	}
	if err := os.WriteFile(path, body, pepperFetchFileMode); err != nil {
		logger.Warn("federation: store sealed pepper failed, keeping APP_PEPPER fallback", zap.Error(err))
		return
	}
	if err := os.Chmod(path, pepperFetchFileMode); err != nil {
		logger.Warn("federation: seal pepper file permissions failed", zap.Error(err))
		return
	}
	logger.Info("federation: stored the sealed federation pepper fetched through the federation-pepper listing")
}

// FetchPepperAfterEnrollment polls the status until it reports enrolled (or
// ctx is done), then runs EnsureSealedPepper exactly once — the
// post-enrollment pepper fetch wired by registerFederation, which starts it
// in the background beside the enroller's own retry loop.
// Parameters: ctx bounds the wait and the fetch; status is the enroller
// published as contracts.GatewayStatus; directory and hooks are the gateway
// listing and WebhookInvoker seams; logger reports and tolerates nil.
// Returns nothing; never panics.
func FetchPepperAfterEnrollment(ctx context.Context, status contracts.GatewayStatus, directory contracts.ListingDirectory, hooks contracts.WebhookInvoker, logger *zap.Logger) {
	if status == nil {
		return
	}
	ticker := time.NewTicker(pepperFetchPollInterval)
	defer ticker.Stop()
	for !status.Enrolled() {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
	EnsureSealedPepper(ctx, directory, hooks, logger)
}
