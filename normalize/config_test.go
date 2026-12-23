package normalize

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestParseConfig(t *testing.T) {
	t.Parallel()

	cfg, err := ParseConfig("inline", []byte("skipResources:\n- kind: Event\nexcludeNamespaces:\n- kube-*\n"))
	if err != nil {
		t.Fatal(err)
	}

	if !cfg.SkipsEveryResourceOf("", "Event") || cfg.SkipsEveryResourceOf("", "ConfigMap") {
		t.Fatal("SkipsEveryResourceOf: expected Event only")
	}

	if got := cfg.ExcludeNamespaces(); !slices.Equal(got, []string{"kube-*"}) {
		t.Fatalf("ExcludeNamespaces() = %v", got)
	}

	_, err = ParseConfig("inline", []byte("rules: []\n"))
	if err == nil || !strings.Contains(err.Error(), `legacy key "rules"`) {
		t.Fatalf("expected legacy key error, got %v", err)
	}

	_, err = ParseConfig("inline", []byte("removeFields:\n- fields:\n  - {path: spec.a, ifSiblingAbsent: \" \"}\n"))
	if err == nil || !strings.Contains(err.Error(), "'ifSiblingAbsent' must not be empty") {
		t.Fatalf("expected empty sibling error, got %v", err)
	}

	// Two empty keys: the error is the same every time, not the one that
	// a map iteration happens to find first.
	for range 20 {
		_, err = ParseConfig("inline", []byte("removeFields:\n- fields:\n  - {path: spec.a, ifSiblingPresent: \"\", ifSiblingAbsent: \"\"}\n"))
		if err == nil || !strings.Contains(err.Error(), "'ifSiblingPresent' must not be empty") {
			t.Fatalf("expected the error of ifSiblingPresent, got %v", err)
		}
	}
}

func TestRuleIDs(t *testing.T) {
	t.Parallel()

	cfg, err := ParseConfig("my.yaml", []byte(`
removeFields:
- id: drop-build-id
  fields: [metadata.annotations.example\.com/build-id]
- fields: [spec.replicas]
skipResources:
- id: events
  kind: Event
quantityFields:
- id: db-size
  kind: Database
  fields: [spec.size]
setMetadata:
- id: team
  labels: {team: a}
`))
	if err != nil {
		t.Fatal(err)
	}

	got := []string{
		cfg.removeRules[0].Origin, cfg.removeRules[1].Origin, cfg.skipRules[0].Origin,
		cfg.quantityRules[0].Origin, cfg.setMetadataRules[0].Origin,
	}
	want := []string{
		"removeFields[drop-build-id] in my.yaml", "removeFields[2] in my.yaml", "skipResources[events] in my.yaml",
		"quantityFields[db-size] in my.yaml", "setMetadata[team] in my.yaml",
	}

	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}

	for _, tc := range []struct{ config, err string }{
		{"skipResources:\n- {id: a, kind: A}\n- {id: a, kind: B}\n", `skipResources[2] in my.yaml: id "a" is used twice`},
		{"removeFields:\n- {id: Drop, fields: [x]}\n", `removeFields[1] in my.yaml: id "Drop": use lowercase`},
		{"removeFields:\n- {id: '1', fields: [x]}\n", `id "1": use lowercase`},
		{"setMetadata:\n- {id: a_b, labels: {a: b}}\n", `setMetadata[1] in my.yaml: id "a_b"`},
	} {
		_, err := ParseConfig("my.yaml", []byte(tc.config))
		if err == nil || !strings.Contains(err.Error(), tc.err) {
			t.Errorf("config %q: got error %v, want %q", tc.config, err, tc.err)
		}
	}
}

// Every rule of the common config has an id, so explain and the skip
// summary name it by a name that does not change when rules are added.
func TestCommonConfigRuleIDs(t *testing.T) {
	t.Parallel()

	cfg, err := ParseConfig("common config", commonConfig)
	if err != nil {
		t.Fatal(err)
	}

	origins := make([]string, 0, len(cfg.removeRules)+len(cfg.quantityRules)+len(cfg.skipRules)+len(cfg.setMetadataRules))
	for _, r := range cfg.removeRules {
		origins = append(origins, r.Origin)
	}

	for _, r := range cfg.quantityRules {
		origins = append(origins, r.Origin)
	}

	for _, r := range cfg.skipRules {
		origins = append(origins, r.Origin)
	}

	for _, r := range cfg.setMetadataRules {
		origins = append(origins, r.Origin)
	}

	for _, o := range origins {
		if regexp.MustCompile(`^\w+\[[0-9]+\]`).MatchString(o) {
			t.Errorf("rule without id: %s", o)
		}
	}
}
