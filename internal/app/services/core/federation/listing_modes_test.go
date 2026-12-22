package federation

import (
	"context"
	"errors"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/app/contracts"

	"github.com/stretchr/testify/assert"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

// TestWarnAsyncReplyListings_WarnsPerAsyncListing covers the T13 assertion:
// one warning is logged per async listing among modify-profile on the
// automation party and federation-pepper (any provider).
func TestWarnAsyncReplyListings_WarnsPerAsyncListing(t *testing.T) {
	directory := &pepperDirectory{listed: []contracts.Listing{
		{ListingID: "lst-modify-async", ProviderPartyID: "party-automation", Name: modifyProfileListingName, Invocation: "webhook", Mode: "async"},
		{ListingID: "lst-modify-sync", ProviderPartyID: "party-automation", Name: modifyProfileListingName, Invocation: "webhook", Mode: "sync"},
		{ListingID: "lst-modify-other", ProviderPartyID: "party-other", Name: modifyProfileListingName, Invocation: "webhook", Mode: "async"},
		{ListingID: "lst-pepper-async", ProviderPartyID: "party-konsulin", Name: pepperListingName, Invocation: "webhook", Mode: "async"},
		{ListingID: "lst-pepper-sync", ProviderPartyID: "party-other", Name: pepperListingName, Invocation: "webhook", Mode: "sync"},
		{ListingID: "lst-other-async", ProviderPartyID: "party-automation", Name: "send-magiclink", Invocation: "webhook", Mode: "async"},
	}}
	core, logs := observer.New(zap.WarnLevel)

	WarnAsyncReplyListings(context.Background(), directory, "party-automation", zap.New(core))

	assert.Equal(t, 2, logs.Len(), "exactly one warning per matching async listing")
	assert.Equal(t, 1, directory.listCalls, "listing discovery must run once")
	ids := []string{}
	for _, entry := range logs.All() {
		if id, ok := entry.ContextMap()["listing_id"].(string); ok {
			ids = append(ids, id)
		}
	}
	assert.ElementsMatch(t, []string{"lst-modify-async", "lst-pepper-async"}, ids)
}

// TestWarnAsyncReplyListings_SilentWhenSyncOrAbsent covers the T13 assertion:
// nothing is logged when the relevant listings are sync or absent.
func TestWarnAsyncReplyListings_SilentWhenSyncOrAbsent(t *testing.T) {
	cases := map[string][]contracts.Listing{
		"all sync": {
			{ListingID: "lst-modify-sync", ProviderPartyID: "party-automation", Name: modifyProfileListingName, Invocation: "webhook", Mode: "sync"},
			{ListingID: "lst-pepper-sync", ProviderPartyID: "party-konsulin", Name: pepperListingName, Invocation: "webhook", Mode: "sync"},
		},
		"not listed": {},
		"unrelated async": {
			{ListingID: "lst-other-async", ProviderPartyID: "party-automation", Name: "send-magiclink", Invocation: "webhook", Mode: "async"},
			{ListingID: "lst-modify-other-party", ProviderPartyID: "party-other", Name: modifyProfileListingName, Invocation: "webhook", Mode: "async"},
		},
	}
	for name, listed := range cases {
		t.Run(name, func(t *testing.T) {
			directory := &pepperDirectory{listed: listed}
			core, logs := observer.New(zap.WarnLevel)

			WarnAsyncReplyListings(context.Background(), directory, "party-automation", zap.New(core))

			assert.Zero(t, logs.Len(), "no warning expected")
		})
	}
}

// TestWarnAsyncReplyListings_ToleratesDiscoveryErrorAndNil covers the T13
// contract: discovery errors are logged at warn and swallowed, and nil
// directory or logger are tolerated without panic.
func TestWarnAsyncReplyListings_ToleratesDiscoveryErrorAndNil(t *testing.T) {
	directory := &pepperDirectory{listErr: errors.New("gateway down")}
	core, logs := observer.New(zap.WarnLevel)

	WarnAsyncReplyListings(context.Background(), directory, "party-automation", zap.New(core))

	assert.Equal(t, 1, logs.Len(), "discovery error must be logged at warn and swallowed")

	WarnAsyncReplyListings(context.Background(), nil, "party-automation", zap.NewNop())

	directory = &pepperDirectory{listed: []contracts.Listing{
		{ListingID: "lst-modify-async", ProviderPartyID: "party-automation", Name: modifyProfileListingName, Invocation: "webhook", Mode: "async"},
	}}
	WarnAsyncReplyListings(context.Background(), directory, "party-automation", nil)
}
