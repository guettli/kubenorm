package normalize

import (
	"slices"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestParseNamespacesCSV_ClusterAndGlobs(t *testing.T) {
	t.Parallel()

	got, err := ParseNamespacesCSV("_cluster, team-*,kube-system,_*,[a-c]?")
	if err != nil {
		t.Fatal(err)
	}

	if want := []string{ClusterNamespace, "team-*", "kube-system", "_*", "[a-c]?"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestParseNamespacesCSV_Invalid(t *testing.T) {
	t.Parallel()

	for _, in := range []string{"Foo", "a b", "-a", "a_b", "_other", "[", "Team-*", "a/b*", "a.*"} {
		_, err := ParseNamespacesCSV(in)
		if err == nil {
			t.Errorf("%q: expected an error", in)
		}
	}
}

func nsTestItem(kind, namespace, name string) *unstructured.Unstructured {
	item := &unstructured.Unstructured{}
	item.SetAPIVersion("v1")
	item.SetKind(kind)
	item.SetNamespace(namespace)
	item.SetName(name)

	return item
}

func TestNamespacesFilter(t *testing.T) {
	t.Parallel()

	cm := nsTestItem("ConfigMap", "a", "c")
	otherCM := nsTestItem("ConfigMap", "b", "c")
	role := nsTestItem("ClusterRole", "", "r")
	nsA := nsTestItem(kindNamespace, "", "a")
	nsB := nsTestItem(kindNamespace, "", "b")
	noNamespace := nsTestItem("ConfigMap", "", "x")
	nsTeam := nsTestItem(kindNamespace, "", "team-x")

	tests := []struct {
		namespaces []string
		kept       []*unstructured.Unstructured
		dropped    []*unstructured.Unstructured
	}{
		{[]string{"a"}, []*unstructured.Unstructured{cm, nsA}, []*unstructured.Unstructured{otherCM, role, nsB, noNamespace}},
		{[]string{ClusterNamespace}, []*unstructured.Unstructured{role, nsA, nsB, noNamespace}, []*unstructured.Unstructured{cm, otherCM}},
		{[]string{"a", ClusterNamespace}, []*unstructured.Unstructured{cm, role, nsA, nsB, noNamespace}, []*unstructured.Unstructured{otherCM}},
		{[]string{"?"}, []*unstructured.Unstructured{cm, otherCM, nsA, nsB}, []*unstructured.Unstructured{role, noNamespace, nsTeam}},
		{[]string{"*"}, []*unstructured.Unstructured{cm, otherCM, role, nsA, nsTeam, noNamespace}, nil},
		{[]string{"_*"}, []*unstructured.Unstructured{role, nsA, noNamespace}, []*unstructured.Unstructured{cm}},
		{[]string{"team-*"}, []*unstructured.Unstructured{nsTeam}, []*unstructured.Unstructured{cm, role, nsA, noNamespace}},
	}

	for _, tt := range tests {
		o := &Options{Namespaces: tt.namespaces}

		for _, item := range tt.kept {
			if !o.Include(item, item.GetNamespace() != "") {
				t.Errorf("%v: %s %s/%s dropped", tt.namespaces, item.GetKind(), item.GetNamespace(), item.GetName())
			}
		}

		for _, item := range tt.dropped {
			if o.Include(item, item.GetNamespace() != "") {
				t.Errorf("%v: %s %s/%s kept", tt.namespaces, item.GetKind(), item.GetNamespace(), item.GetName())
			}
		}
	}
}

func TestUnmatchedNamespaces(t *testing.T) {
	t.Parallel()

	resource := func(item *unstructured.Unstructured) Resource {
		return Resource{Object: item.Object}
	}

	o := &Options{Namespaces: []string{"a", "b", "team-*", ClusterNamespace, "typo"}}
	side1 := []Resource{resource(nsTestItem("ConfigMap", "a", "c"))}
	side2 := []Resource{resource(nsTestItem(kindNamespace, "", "b")), resource(nsTestItem("ConfigMap", "team-x", "c"))}

	got := o.UnmatchedNamespaces(side1, side2)
	if want := []string{"typo"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}

	sops := []Resource{{Object: nsTestItem("ConfigMap", "typo", "c").Object, SOPSEncrypted: true}}
	if got := o.UnmatchedNamespaces(side1, side2, sops); !slices.Equal(got, []string{"typo"}) {
		t.Fatalf("SOPS-encrypted resources must not match: got %v", got)
	}

	if got := (&Options{}).UnmatchedNamespaces(side1); got != nil {
		t.Fatalf("no filter: got %v, want nil", got)
	}
}

func TestNamespacesFilterReason(t *testing.T) {
	t.Parallel()

	o := &Options{Namespaces: []string{"zz"}}

	tests := map[string]*unstructured.Unstructured{
		"--namespaces: namespace not selected":                                   nsTestItem("ConfigMap", "a", "c"),
		"--namespaces: Namespace object, neither its name nor _cluster selected": nsTestItem(kindNamespace, "", "team-x"),
		"--namespaces: resource without namespace, _cluster not selected":        nsTestItem("ClusterRole", "", "r"),
	}

	for want, item := range tests {
		if got := o.flagFilterReason(item, item.GetNamespace() != ""); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestNamespacesSeeAddedNamespace(t *testing.T) {
	t.Parallel()

	o := &Options{AddNamespaceIfMissing: "q", Namespaces: []string{"q"}}
	input := []Resource{{Object: nsTestItem("ConfigMap", "", "c").Object}}

	kept, err := o.Process(input)
	if err != nil {
		t.Fatal(err)
	}

	if len(kept) != 1 || kept[0].Unstructured().GetNamespace() != "q" {
		t.Fatalf("expected the ConfigMap in q, got %v", kept)
	}

	if got := o.UnmatchedNamespaces(input); got != nil {
		t.Fatalf("expected no unmatched namespaces, got %v", got)
	}
}

func TestSkipOwnedReason(t *testing.T) {
	t.Parallel()

	o := &Options{SkipOwned: true}
	item := nsTestItem("RoleBinding", "kafka", "rb")
	item.SetOwnerReferences([]metav1.OwnerReference{
		{APIVersion: "kafka.strimzi.io/v1", Kind: "Kafka", Name: "sup", UID: "1"},
		{APIVersion: "v1", Kind: "ConfigMap", Name: "other", UID: "2"},
	})

	if got, want := o.SkipReason(item, true), (Skip{Reason: "--skip-owned: has ownerReference", Detail: "Kafka/sup (+1 more)"}); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestProcessSkipped(t *testing.T) {
	t.Parallel()

	owned := nsTestItem("ConfigMap", "a", "owned")
	owned.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "v1", Kind: "Secret", Name: "s", UID: "1"}})

	input := []Resource{
		{Object: nsTestItem("ConfigMap", "a", "kept").Object},
		{Object: owned.Object},
		{Object: nsTestItem("ConfigMap", "b", "other").Object},
		{Object: nsTestItem("ConfigMap", "a", "sops").Object, SOPSEncrypted: true},
	}

	kept, skipped, err := (&Options{SkipOwned: true, Namespaces: []string{"a"}}).ProcessSkipped(input)
	if err != nil {
		t.Fatal(err)
	}

	if len(kept) != 1 || kept[0].Unstructured().GetName() != "kept" {
		t.Fatalf("expected only kept, got %v", kept)
	}

	got := make([]string, 0, len(skipped))
	for _, s := range skipped {
		got = append(got, s.Resource.Unstructured().GetName()+": "+s.String())
	}

	want := []string{
		"sops: SOPS-encrypted",
		"owned: --skip-owned: has ownerReference Secret/s",
		"other: --namespaces: namespace not selected",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestSkipCounts(t *testing.T) {
	t.Parallel()

	counts := NewSkipCounts("old", "new")
	counts.Add(0, Skip{Reason: "skipResources[pods] in common config"}, nsTestItem("Pod", "a", "p"))
	counts.Add(0, Skip{Reason: "skipResources[pods] in common config"}, nsTestItem("Pod", "a", "q"))
	counts.Add(1, Skip{Reason: "skipResources[pods] in common config"}, nsTestItem("Pod", "b", "p"))

	encrypted := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "ENC[AES256_GCM,data:x/y,iv:1,tag:2,type:str]",
		"kind":       "ENC[AES256_GCM,data:ka,iv:1,tag:2,type:str]",
	}}
	counts.AddSkipped(1, []Skipped{{Skip{Reason: skipReasonSOPS}, Resource{Object: encrypted.Object}}})

	role := nsTestItem("RoleBinding", "a", "rb")
	role.SetAPIVersion("rbac.authorization.k8s.io/v1")
	counts.Add(0, Skip{Reason: "--skip-owned: has ownerReference", Detail: "Kafka/sup"}, role)

	var b strings.Builder

	err := counts.WriteSummary(&b)
	if err != nil {
		t.Fatal(err)
	}

	want := "Skipped resources                          old  new\n" +
		"  --skip-owned: has ownerReference\n" +
		"    RoleBinding.rbac.authorization.k8s.io    1    0\n" +
		"  SOPS-encrypted\n" +
		"    (encrypted)                              0    1\n" +
		"  skipResources[pods] in common config\n" +
		"    Pod                                      2    1\n"
	if got := b.String(); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}

	b.Reset()

	err = NewSkipCounts("old", "new").WriteSummary(&b)
	if err != nil || b.Len() != 0 {
		t.Fatalf("expected no output without skips, got %q, %v", b.String(), err)
	}
}

func TestSkipCountsUncounted(t *testing.T) {
	t.Parallel()

	skip := Skip{Reason: "--kind: kind not selected"}
	pod := nsTestItem("Pod", "a", "p")

	counts := NewSkipCounts("old", "new")
	counts.Add(0, skip, pod)
	counts.Add(0, skip, pod)
	counts.MarkUncounted(1, skip, pod)

	var b strings.Builder

	err := counts.WriteSummary(&b)
	if err != nil {
		t.Fatal(err)
	}

	// Without a note, only the "-".
	want := "Skipped resources  old  new\n" +
		"  --kind: kind not selected\n" +
		"    Pod              2    -\n"
	if got := b.String(); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}

	counts.SetUncountedNote("not listed")
	b.Reset()

	err = counts.WriteSummary(&b)
	if err != nil {
		t.Fatal(err)
	}

	if got := b.String(); got != want+"  -: not listed\n" {
		t.Fatalf("expected the note, got:\n%s", got)
	}

	rows := counts.Rows()
	if len(rows) != 1 || rows[0].Uncounted[0] || !rows[0].Uncounted[1] || rows[0].Counts[0] != 2 {
		t.Fatalf("unexpected rows %+v", rows)
	}

	// Marking alone creates the row.
	only := NewSkipCounts("old", "new")
	only.MarkUncounted(0, skip, pod)

	if rows := only.Rows(); len(rows) != 1 || !rows[0].Uncounted[0] || rows[0].Counts[1] != 0 {
		t.Fatalf("unexpected rows %+v", rows)
	}
}

func TestSkipCountsUncountedHidesCount(t *testing.T) {
	t.Parallel()

	skip := Skip{Reason: "r"}
	pod := nsTestItem("Pod", "a", "p")

	counts := NewSkipCounts("old", "new")
	counts.SetUncountedNote("note")
	counts.Add(1, skip, pod)

	var b strings.Builder

	err := counts.WriteSummary(&b)
	if err != nil {
		t.Fatal(err)
	}

	// A note without unknown counts is not written.
	if strings.Contains(b.String(), "note") {
		t.Fatalf("unexpected note:\n%s", b.String())
	}

	// Marking a counted column hides the count; Rows keeps it.
	counts.MarkUncounted(1, skip, pod)
	b.Reset()

	err = counts.WriteSummary(&b)
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(b.String(), "    Pod              0    -\n") || !strings.HasSuffix(b.String(), "  -: note\n") {
		t.Fatalf("expected the count hidden:\n%s", b.String())
	}

	if rows := counts.Rows(); rows[0].Counts[1] != 1 || !rows[0].Uncounted[1] {
		t.Fatalf("unexpected rows %+v", rows)
	}
}
