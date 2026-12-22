package utils

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCoreCallContextSetsKeepCacheAlive asserts that CoreCallContext returns a
// user context whose _default entry sets keepCacheAlive to true, which is what
// makes the SuperTokens SDK skip its unsynchronised write to the process-global
// querier cache tag.
func TestCoreCallContextSetsKeepCacheAlive(t *testing.T) {
	ctx := CoreCallContext()
	require.NotNil(t, ctx, "CoreCallContext must return a non-nil user context")

	defaults, ok := (*ctx)["_default"].(map[string]interface{})
	require.True(t, ok, "_default must be a map[string]interface{}")

	keepCacheAlive, ok := defaults["keepCacheAlive"].(bool)
	require.True(t, ok, "keepCacheAlive must be a bool")
	assert.True(t, keepCacheAlive, "keepCacheAlive must be true")
}

// TestCoreCallContextReturnsIndependentMaps asserts that every call returns its
// own map, because the SDK writes its per-call core cache back into the context
// it was handed.
func TestCoreCallContextReturnsIndependentMaps(t *testing.T) {
	first := CoreCallContext()
	second := CoreCallContext()

	(*first)["marker"] = "first-only"
	firstDefaults := (*first)["_default"].(map[string]interface{})
	firstDefaults["marker"] = "first-only"

	_, leakedToSecond := (*second)["marker"]
	assert.False(t, leakedToSecond, "a top-level write on one context must not reach another")

	secondDefaults, ok := (*second)["_default"].(map[string]interface{})
	require.True(t, ok, "_default must be a map[string]interface{}")
	_, leakedDefault := secondDefaults["marker"]
	assert.False(t, leakedDefault, "a _default write on one context must not reach another")
}
