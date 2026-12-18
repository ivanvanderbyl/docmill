package page

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestScanResourceNames(t *testing.T) {
	cases := map[string]struct {
		content  string
		fonts    []string
		xobjects []string
	}{
		"names bind to their operator": {
			content:  "/GS1 gs BT /F1 12 Tf (text /F9 9 Tf) Tj ET /Cs1 cs /Im1 Do /MC0 BMC",
			fonts:    []string{"F1"},
			xobjects: []string{"Im1"},
		},
		"escaped name": {
			content:  "/F#31 9 Tf /Im#20A Do",
			fonts:    []string{"F1"},
			xobjects: []string{"Im A"},
		},
		// The image data holds an end marker followed by an opening
		// parenthesis. A scan that resumes after the first marker reads the
		// rest of the content as one string and misses the name.
		"inline image data with an end marker and a parenthesis": {
			content:  "BI /W 2 /H 1 /BPC 8 /CS /G ID a EI (b EI /Im1 Do",
			xobjects: []string{"Im1"},
		},
		"two inline images": {
			content:  "BI /W 1 /H 1 ID ( EI /Im1 Do BI /W 1 /H 1 ID ( EI BT /F2 9 Tf ET",
			fonts:    []string{"F2"},
			xobjects: []string{"Im1"},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			names, ok := ScanResourceNames([]byte(tc.content))

			require.True(t, ok)
			require.ElementsMatch(t, tc.fonts, slices.Collect(maps.Keys(names.Fonts)))
			require.ElementsMatch(t, tc.xobjects, slices.Collect(maps.Keys(names.XObjects)))
		})
	}
}

func TestScanResourceNamesReportsUnreliableScans(t *testing.T) {
	t.Run("name longer than the tokenizer keeps", func(t *testing.T) {
		_, ok := ScanResourceNames([]byte("/" + strings.Repeat("n", kMaxWordLength) + " Do"))

		require.False(t, ok)
	})

	// Every candidate end marker is followed by an unclosed string that runs
	// to the end of the content, so each rescan reads the rest of the content
	// and the work grows with the square of its length.
	t.Run("rescanning exceeds its bound", func(t *testing.T) {
		_, ok := ScanResourceNames([]byte("BI ID " + strings.Repeat("(EI ", 4000)))

		require.False(t, ok)
	})
}
