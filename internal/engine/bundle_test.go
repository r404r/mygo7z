package engine

import (
	"errors"
	"strings"
	"testing"
)

func TestBundleDigestFormat(t *testing.T) {
	first := strings.Repeat("a1", 32)
	second := strings.Repeat("b2", 32)
	for _, test := range []struct {
		name  string
		value string
		count int
		want  bool
	}{
		{"one", first, 1, true},
		{"two and ordered", first + "," + second, 2, true},
		{"empty", "", 1, false},
		{"short", first[:63], 1, false},
		{"upper case", strings.ToUpper(first), 1, false},
		{"non-hex", strings.Repeat("g", 64), 1, false},
		{"whitespace", first + ", " + second, 2, false},
		{"missing DLL digest", first, 2, false},
		{"extra digest", first + "," + second, 1, false},
		{"trailing separator", first + ",", 1, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			out, err := parseBundleDigests(test.value, test.count)
			if !test.want {
				if !errors.Is(err, ErrBundleDigests) {
					t.Fatalf("invalid digests accepted: %v", err)
				}
				return
			}
			if err != nil || len(out) != test.count || out[0][0] != 0xa1 ||
				(test.count == 2 && out[1][0] != 0xb2) {
				t.Fatalf("wrong parsed digests: %x, %v", out, err)
			}
		})
	}
}
