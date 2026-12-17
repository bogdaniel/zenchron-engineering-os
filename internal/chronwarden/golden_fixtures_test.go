package chronwarden

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// goldenFixture reads one golden file of a fixture directory copied under testdata/fixtures.
func goldenFixture(t *testing.T, dir, name, extension string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata/fixtures", dir, name+extension))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// checkEveryGoldenResponse runs parse over every golden response in a fixture directory, with the id its request names.
func checkEveryGoldenResponse(t *testing.T, dir string, parse func(response []byte, id string) error) {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join("testdata/fixtures", dir, "*.response"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("%s: found %d responses, %v", dir, len(paths), err)
	}
	for _, path := range paths {
		request, err := os.ReadFile(strings.TrimSuffix(path, ".response") + ".request")
		if err != nil {
			t.Fatal(err)
		}
		response, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		// An empty request file names no id; the core answers it as "-".
		id := "-"
		if lines := strings.Split(string(request), "\n"); len(lines) > 1 {
			id = strings.TrimPrefix(lines[1], "request ")
		}
		if err := parse(response, id); err != nil {
			t.Errorf("%s: %v", filepath.Base(path), err)
		}
	}
}
