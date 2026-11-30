// Package resources embeds static files the binary needs at runtime so they
// do not depend on the process working directory.
package resources

import _ "embed"

// RBACModel is the Casbin RBAC model (resources/rbac_model.conf). Its matcher
// calls pathMatch, which callers must register on the enforcer.
//
//go:embed rbac_model.conf
var RBACModel string
