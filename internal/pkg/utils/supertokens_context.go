package utils

import "github.com/supertokens/supertokens-golang/supertokens"

// CoreCallContext returns a fresh SuperTokens user context carrying
// _default.keepCacheAlive = true.
//
// supertokens-golang writes its package-level querierGlobalCacheTag inside
// Querier.InvalidateCoreCallCache without holding querierLock, and it skips that
// write only when the caller's user context sets keepCacheAlive. Direct recipe
// calls that pass no context therefore race with every other concurrent core
// call in the same process.
//
// The map is built per call because the SDK writes its per-call core cache back
// into the context it was handed, so contexts must never be shared.
//
// Returns: a SuperTokens user context safe to pass to a single SDK call.
func CoreCallContext() supertokens.UserContext {
	ctx := map[string]interface{}{
		"_default": map[string]interface{}{
			"keepCacheAlive": true,
		},
	}
	return &ctx
}
