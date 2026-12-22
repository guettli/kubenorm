package normalize

import (
	"slices"
	"strings"
	"testing"
)

func TestParseKindsCSV(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		in      string
		want    []string
		wantErr string
	}{
		{in: "", want: nil},
		{in: "  ", want: nil},
		{in: "ConfigMap", want: []string{"ConfigMap"}},
		{in: " ConfigMap , Cluster* ,", want: []string{"ConfigMap", "Cluster*"}},
		{in: ",", wantErr: "no patterns found"},
		{in: "Config[Map", wantErr: `invalid kind glob "Config[Map"`},
	} {
		got, err := ParseKindsCSV(tc.in)

		switch {
		case tc.wantErr != "":
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("%q: got %v, want error %q", tc.in, err, tc.wantErr)
			}
		case err != nil:
			t.Errorf("%q: %v", tc.in, err)
		case !slices.Equal(got, tc.want) || (got == nil) != (tc.want == nil):
			t.Errorf("%q: got %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestConfigAddExcludeNamespacesCSV(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		in      string
		want    []string
		wantErr string
	}{
		{in: "", want: nil},
		{in: "kube-*", want: []string{"kube-*"}},
		{in: " kube-* , cattle-system ,", want: []string{"kube-*", "cattle-system"}},
		{in: " , ", wantErr: "no patterns found"},
		{in: "kube-[", wantErr: `invalid glob "kube-["`},
	} {
		cfg := &Config{}

		err := cfg.AddExcludeNamespacesCSV(tc.in)

		switch {
		case tc.wantErr != "":
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("%q: got %v, want error %q", tc.in, err, tc.wantErr)
			}
		case err != nil:
			t.Errorf("%q: %v", tc.in, err)
		case !slices.Equal(cfg.ExcludeNamespaces(), tc.want):
			t.Errorf("%q: got %q, want %q", tc.in, cfg.ExcludeNamespaces(), tc.want)
		}
	}

	// A second call adds to the first.
	cfg := &Config{}
	if cfg.AddExcludeNamespacesCSV("a") != nil || cfg.AddExcludeNamespacesCSV("b") != nil {
		t.Fatal("unexpected error")
	}

	if got := cfg.ExcludeNamespaces(); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("got %q, want [a b]", got)
	}
}

func TestConfigAddSkipNameGlob(t *testing.T) {
	t.Parallel()

	resources := []Resource{
		{Object: map[string]any{"apiVersion": "v1", "kind": "ConfigMap", "metadata": map[string]any{"name": "web-config", "namespace": "demo"}}},
		{Object: map[string]any{"apiVersion": "v1", "kind": "ConfigMap", "metadata": map[string]any{"name": "my-web-config", "namespace": "demo"}}},
	}

	cfg := &Config{}

	err := cfg.AddSkipNameGlob("web-*")
	if err != nil {
		t.Fatal(err)
	}

	kept, skipped, err := (&Options{Config: cfg}).ProcessSkipped(CloneResources(resources))
	if err != nil {
		t.Fatal(err)
	}

	// Anchored: my-web-config does not match web-*.
	if len(kept) != 1 || kept[0].Unstructured().GetName() != "my-web-config" {
		t.Fatalf("kept %v", kept)
	}

	if len(skipped) != 1 || !strings.Contains(skipped[0].String(), "--skip-name-glob web-*") {
		t.Fatalf("skipped %v, want one by --skip-name-glob web-*", skipped)
	}

	// Empty is a no-op, an invalid glob an error.
	cfg = &Config{}
	if cfg.AddSkipNameGlob("  ") != nil || len(cfg.skipRules) != 0 {
		t.Fatalf("empty glob added %d rules", len(cfg.skipRules))
	}

	err = cfg.AddSkipNameGlob("web-[")
	if err == nil || !strings.Contains(err.Error(), "invalid skip-name-glob") {
		t.Fatalf("got %v, want an invalid skip-name-glob error", err)
	}
}
