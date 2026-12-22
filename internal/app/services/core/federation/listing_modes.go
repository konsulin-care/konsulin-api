package federation

import (
	"context"

	"github.com/konsulin-care/konsulin-api/internal/app/contracts"

	"go.uber.org/zap"
)

// modifyProfileListingName is the automation-owned listing whose reply the
// backend needs; it must be sync ("async" would break the caller flow).
const modifyProfileListingName = "modify-profile"

// asyncListingMode is the listing invocation mode that returns 202 and
// requires an asynchronous reply instead of an inline envelope.
const asyncListingMode = "async"

// WarnAsyncReplyListings inspects the active webhook listings and logs one
// warning for every listing the backend needs an inline reply from that is
// configured with Mode "async": the modify-profile listing provided by
// automationPartyID and any federation-pepper listing regardless of provider.
// Discovery errors are logged at warn and swallowed; nil directory or nil
// logger are tolerated.
// Parameters: ctx bounds the discovery read; directory reads the gateway
// listing set (may be nil, then nothing is read); automationPartyID is the
// providing party whose modify-profile listing is checked; logger reports
// warnings and may be nil (a nop logger is used then).
// Returns nothing; never panics.
func WarnAsyncReplyListings(ctx context.Context, directory contracts.ListingDirectory, automationPartyID string, logger *zap.Logger) {
	if directory == nil {
		return
	}
	if logger == nil {
		logger = zap.NewNop()
	}
	listings, err := directory.ListWebhookListings(ctx)
	if err != nil {
		logger.Warn("federation: webhook listing discovery failed while checking listing modes", zap.Error(err))
		return
	}
	for _, listed := range listings {
		if listed.Mode != asyncListingMode {
			continue
		}
		if listed.Name == pepperListingName {
			logger.Warn("federation: federation-pepper listing is async but the backend needs an inline reply",
				zap.String("listing_id", listed.ListingID),
				zap.String("provider_party_id", listed.ProviderPartyID),
				zap.String("mode", listed.Mode))
			continue
		}
		if listed.Name == modifyProfileListingName && listed.ProviderPartyID == automationPartyID {
			logger.Warn("federation: modify-profile listing is async but the backend needs an inline reply",
				zap.String("listing_id", listed.ListingID),
				zap.String("provider_party_id", listed.ProviderPartyID),
				zap.String("mode", listed.Mode))
		}
	}
}
