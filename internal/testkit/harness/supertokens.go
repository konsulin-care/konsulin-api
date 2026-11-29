package harness

import (
	"sync"

	"github.com/supertokens/supertokens-golang/recipe/passwordless"
	"github.com/supertokens/supertokens-golang/recipe/passwordless/plessmodels"
	"github.com/supertokens/supertokens-golang/recipe/session"
	"github.com/supertokens/supertokens-golang/supertokens"
)

// initSuperTokensOnce guards supertokens.Init: the SDK allows exactly one
// initialisation per process, while every App boots its own router.
var initSuperTokensOnce sync.Once

// ensureSuperTokens initialises the SuperTokens SDK once per process.
// SetupRoutes needs it because it reads supertokens.GetAllCORSHeaders while
// building the CORS options, and the SuperTokens middleware needs it at
// request time. The fake SessionReader means no SuperTokens core is contacted.
func ensureSuperTokens() {
	initSuperTokensOnce.Do(func() {
		_ = supertokens.Init(supertokens.TypeInput{
			AppInfo: supertokens.AppInfo{
				AppName:       "konsulin-test",
				APIDomain:     "http://localhost:3001",
				WebsiteDomain: "http://localhost:3000",
			},
			Supertokens: &supertokens.ConnectionInfo{ConnectionURI: "http://localhost:3567"},
			RecipeList: []supertokens.Recipe{
				passwordless.Init(plessmodels.TypeInput{
					FlowType:           "MAGIC_LINK",
					ContactMethodEmail: plessmodels.ContactMethodEmailConfig{Enabled: true},
				}),
				session.Init(nil),
			},
		})
	})
}
