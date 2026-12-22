package researchers

import (
	"errors"
	"testing"

	"github.com/konsulin-care/konsulin-api/internal/pkg/exceptions"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// assertBadRequest asserts that err is a 400 CustomError.
func assertBadRequest(t *testing.T, err error) {
	t.Helper()
	require.Error(t, err)
	var customError *exceptions.CustomError
	require.True(t, errors.As(err, &customError), "expected a CustomError, got %T", err)
	assert.Equal(t, 400, customError.StatusCode)
}

func TestNormalizeEmail(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    string
		wantErr bool
	}{
		{
			name: "trims and lowercases a valid email",
			raw:  "  Researcher@Example.COM  ",
			want: "researcher@example.com",
		},
		{
			name: "keeps an already normalized email",
			raw:  "researcher@example.com",
			want: "researcher@example.com",
		},
		{
			name:    "rejects an invalid email",
			raw:     "not-an-email",
			wantErr: true,
		},
		{
			name:    "rejects an empty email",
			raw:     "   ",
			wantErr: true,
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			got, err := NormalizeEmail(testCase.raw)
			if testCase.wantErr {
				assertBadRequest(t, err)
				assert.Empty(t, got)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, testCase.want, got)
		})
	}
}

func TestValidateOrganizationInputs(t *testing.T) {
	tests := []struct {
		name    string
		inputs  []OrganizationInput
		wantErr bool
	}{
		{
			name:   "accepts an empty list",
			inputs: nil,
		},
		{
			name:   "accepts an existing organization by id",
			inputs: []OrganizationInput{{ID: "org-1"}},
		},
		{
			name:   "accepts a rorId with a name",
			inputs: []OrganizationInput{{RorID: "02mhbdp94", Name: "Example University"}},
		},
		{
			name:   "accepts a name-only entry",
			inputs: []OrganizationInput{{Name: "Example Clinic", City: "Jakarta", Country: "ID"}},
		},
		{
			name:   "accepts a rorId with surrounding whitespace and mixed case",
			inputs: []OrganizationInput{{RorID: " 02MHBDp94 ", Name: "Example University"}},
		},
		{
			name:    "rejects a rorId without an id or a name",
			inputs:  []OrganizationInput{{RorID: "02mhbdp94"}},
			wantErr: true,
		},
		{
			name:    "rejects an entry with none of id, rorId+name or name",
			inputs:  []OrganizationInput{{City: "Jakarta"}},
			wantErr: true,
		},
		{
			name:    "rejects a rorId that is too short",
			inputs:  []OrganizationInput{{RorID: "02mhbdp9", Name: "Example University"}},
			wantErr: true,
		},
		{
			name:   "accepts a rorId with uppercase characters after normalization",
			inputs: []OrganizationInput{{RorID: "02MHBDp94", Name: "Example University"}},
		},
		{
			name:    "rejects a rorId with invalid characters",
			inputs:  []OrganizationInput{{RorID: "02mhbdp-4", Name: "Example University"}},
			wantErr: true,
		},
		{
			name: "rejects the first invalid entry of many",
			inputs: []OrganizationInput{
				{ID: "org-1"},
				{Country: "ID"},
			},
			wantErr: true,
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			err := ValidateOrganizationInputs(testCase.inputs)
			if testCase.wantErr {
				assertBadRequest(t, err)
				return
			}
			require.NoError(t, err)
		})
	}
}
