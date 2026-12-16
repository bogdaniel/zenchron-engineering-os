package workerapi

import (
	"strings"
	"testing"
)

func TestValidDeletionCommit(t *testing.T) {
	cases := []struct {
		name  string
		value string
		want  bool
	}{
		{name: "valid 40-hex lowercase", value: "0123456789abcdef0123456789abcdef01234567", want: true},
		{name: "empty", value: "", want: false},
		{name: "64-hex sha256", value: strings.Repeat("a", 64), want: false},
		{name: "uppercase 40-hex", value: strings.Repeat("A", 40), want: false},
		{name: "short hex", value: strings.Repeat("a", 39), want: false},
		{name: "non-hex", value: strings.Repeat("g", 40), want: false},
	}
	for _, tc := range cases {
		if got := ValidDeletionCommit(tc.value); got != tc.want {
			t.Errorf("ValidDeletionCommit(%s) = %v, want %v", tc.name, got, tc.want)
		}
	}
}
