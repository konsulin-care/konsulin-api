package utils

import (
	"strings"
	"testing"
)

// TestNormalizePhoneDigitsStripsNonDigits pins the guardrail that keeps crafted
// RFC3966 input away from the phonenumbers library: normalization reduces any
// string to its digits, so no `tel:` or `;phone-context=` token can survive to
// reach phonenumbers.Parse (GHSA-374v-j3m9-frpm).
func TestNormalizePhoneDigitsStripsNonDigits(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "tel parameter after phone-context",
			input: "5;phone-context=+1;tel:x",
			want:  "51",
		},
		{
			name:  "trailing tel parameter",
			input: "5;phone-context=+49;foo=tel:",
			want:  "549",
		},
		{
			name:  "rfc3966 marker on an indonesian number",
			input: "+62;phone-context=+62;tel:x",
			want:  "6262",
		},
		{
			name:  "formatted international number",
			input: "+62 812-3456-7890",
			want:  "6281234567890",
		},
		{
			name:  "already digits",
			input: "6281234567890",
			want:  "6281234567890",
		},
		{
			name:  "surrounding whitespace",
			input: "  6281234567890  ",
			want:  "6281234567890",
		},
		{
			name:  "markers only",
			input: "tel:;phone-context=",
			want:  "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := NormalizePhoneDigits(tt.input)
			if got != tt.want {
				t.Fatalf("NormalizePhoneDigits(%q) = %q, want %q", tt.input, got, tt.want)
			}
			for _, token := range []string{"tel:", ";phone-context=", "+"} {
				if strings.Contains(got, token) {
					t.Fatalf("NormalizePhoneDigits(%q) = %q, still carries %q", tt.input, got, token)
				}
			}
		})
	}
}

// TestValidateInternationalPhoneDigitsRejectsCraftedInput pins the second half
// of the guardrail: the RFC3966 PoC strings, wrong-length input and non-digits
// are rejected before any phone handling, while a 15-digit international number
// (the E.164 maximum without the '+') is accepted.
func TestValidateInternationalPhoneDigitsRejectsCraftedInput(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		wantErr bool
	}{
		{
			name:    "tel parameter after phone-context",
			input:   "5;phone-context=+1;tel:x",
			wantErr: true,
		},
		{
			name:    "trailing tel parameter",
			input:   "5;phone-context=+49;foo=tel:",
			wantErr: true,
		},
		{
			name:    "rfc3966 marker on an indonesian number",
			input:   "+62;phone-context=+62;tel:x",
			wantErr: true,
		},
		{
			name:    "nine digits",
			input:   "628123456",
			wantErr: true,
		},
		{
			name:    "sixteen digits",
			input:   "6281234567890123",
			wantErr: true,
		},
		{
			name:    "leading zero",
			input:   "08123456789",
			wantErr: true,
		},
		{
			name:    "non-digits mixed in",
			input:   "62812abc890",
			wantErr: true,
		},
		{
			name:    "empty",
			input:   "",
			wantErr: true,
		},
		{
			name:    "fifteen digits accepted",
			input:   "628123456789012",
			wantErr: false,
		},
		{
			name:    "ten digits accepted",
			input:   "6281234567",
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateInternationalPhoneDigits(tt.input)
			if tt.wantErr && err == nil {
				t.Fatalf("ValidateInternationalPhoneDigits(%q) = nil, want an error", tt.input)
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("ValidateInternationalPhoneDigits(%q) = %v, want nil", tt.input, err)
			}
		})
	}
}
