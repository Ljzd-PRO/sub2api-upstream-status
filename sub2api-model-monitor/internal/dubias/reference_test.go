package dubias

import (
	"context"
	"encoding/json"
	"fmt"
	lmfpd "github.com/Ikaleio/dubias/sdk/go"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A regular test never needs a reference download. Set DUBIAS_TEST_BUNDLE_DIR
// to an official bundle.json + chunks directory to exercise the full format.
func TestOfflineReferenceRoundTrip(t *testing.T) {
	source := os.Getenv("DUBIAS_TEST_BUNDLE_DIR")
	if source == "" {
		t.Skip("supply a local bundle directory to exercise official detector data")
	}
	server := httptest.NewServer(http.FileServer(http.Dir(source)))
	defer server.Close()
	ctx := context.Background()
	root := t.TempDir()
	r, err := Refresh(ctx, server.Client(), server.URL, root, "")
	if err != nil {
		t.Fatal(err)
	}
	if !validDigest(r.Digest) || len(r.Models) == 0 || r.BuiltAt == "" {
		t.Fatal("missing versioned catalog")
	}
	cached, err := Load(ctx, filepath.Join(root, r.Digest), r.Digest)
	if err != nil {
		t.Fatal(err)
	}
	// Three saved model responses from the Dubias v0.2.2 SDK conformance
	// case scored-claude-haiku-4.5. See testdata/LICENSE.
	raw, err := os.ReadFile("testdata/scored.json")
	if err != nil {
		t.Fatal(err)
	}
	var outputs []lmfpd.Output
	if err := json.Unmarshal(raw, &outputs); err != nil {
		t.Fatal(err)
	}
	var samples []Sample
	for _, output := range outputs {
		samples = append(samples, Sample{Text: output.Text, Count: len(lmfpd.ParseNumbers(output.Text)), ExpectedCount: output.ExpectedCount})
	}
	a, err := cached.Score(samples)
	if err != nil || a.UsedOutputs != 3 || a.Decision != "scored" {
		t.Fatalf("official score result %#v, error %v", a, err)
	}
	if _, err := Refresh(ctx, server.Client(), server.URL, root, strings.Repeat("0", 64)); err == nil {
		t.Fatal("mismatched pin accepted")
	}
	if _, err := Load(ctx, filepath.Join(root, r.Digest), r.Digest); err != nil {
		t.Fatal("known version lost after failed refresh", err)
	}
}
func TestRejectInvalidReference(t *testing.T) {
	for _, tc := range []struct {
		name, part, data string
		size             int
	}{
		{"path", "../detector.zst", "", 8}, {"size", "abc.zst", "123456789", 8}, {"corrupt", "abc.zst", "bad", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/bundle.json":
					json.NewEncoder(w).Encode(map[string]any{"schema": "lmfpd-data-v1", "detector_schema": "shared-detector-v2", "files": map[string]any{detectorFile: map[string]any{"parts": []string{tc.part}, "sha256": strings.Repeat("0", 64), "bytes": tc.size}}})
				case "/chunks/abc.zst":
					fmt.Fprint(w, tc.data)
				default:
					t.Errorf("unexpected reference URL %s", r.URL.Path)
				}
			}))
			defer server.Close()
			root := t.TempDir()
			if _, err := Refresh(context.Background(), server.Client(), server.URL, root, ""); err == nil {
				t.Fatal("invalid reference accepted")
			}
			entries, _ := os.ReadDir(root)
			if len(entries) != 0 {
				t.Fatal("invalid data published")
			}
		})
	}
}
