package normalize

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/guettli/kubenorm/internal/walk"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	utiljson "k8s.io/apimachinery/pkg/util/json"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/yaml"
)

// StdinPath is the path argument that means "read from stdin".
const StdinPath = "-"

// SourceLabel returns source for messages: "stdin" for StdinPath, else the
// source unchanged.
func SourceLabel(source string) string {
	if source == StdinPath {
		return "stdin"
	}

	return source
}

// Resource is a single Kubernetes object read from a YAML document.
type Resource struct {
	// Object is the decoded YAML document.
	Object map[string]any
	// Source is the file the document was read from ("-" for stdin).
	Source string
	// SOPSEncrypted is true if the document carries SOPS metadata (a
	// top-level "sops" map with a "mac"). Re-encoding such a document
	// reorders keys and breaks the MAC, so Process skips it.
	SOPSEncrypted bool
	// document is the 1-based number of the document in Source, 0 if
	// unknown. It names a patch in errors.
	document int
}

func isSOPSEncrypted(obj map[string]any) bool {
	sops, ok := obj["sops"].(map[string]any)
	if !ok {
		return false
	}

	_, hasMAC := sops["mac"]

	return hasMAC
}

// Unstructured wraps the object without copying it.
func (r *Resource) Unstructured() *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: r.Object}
}

// Namespaced reports whether the resource has metadata.namespace. Without an
// api-server this is the only reliable signal: every resource without
// namespace, also one of a namespaced kind, is treated like a cluster-scoped
// one: it goes to ClusterNamespace and matches it in rules and filters.
func (r *Resource) Namespaced() bool {
	return r.Unstructured().GetNamespace() != ""
}

// RelPath returns the stable relative output path, see RelPath.
func (r *Resource) RelPath() string {
	return RelPath(r.Unstructured(), r.Namespaced())
}

// CloneResources returns a deep copy, so the resources can be processed
// twice (Process modifies objects in place) without parsing again.
func CloneResources(resources []Resource) []Resource {
	out := make([]Resource, len(resources))

	for i, r := range resources {
		out[i] = r
		out[i].Object = deepCopyMap(r.Object)
	}

	return out
}

// ParseYAML parses a (multi-document) YAML stream the way kubectl does
// (sigs.k8s.io/yaml, YAML 1.1 semantics, duplicate keys are an error).
// Documents without metadata (for example kustomization.yaml) and empty
// documents are skipped. Like the api-server it rejects resources whose
// apiVersion, kind, metadata.name, metadata.namespace,
// metadata.generateName or label and annotation values are not strings
// (unquoted "namespace: n" is the boolean false in YAML 1.1). A plain
// integer that would change in decoding (beyond int64) is an error too. Errors number the
// documents like a reader does, documents with only comments included.
func ParseYAML(data []byte, source string) ([]Resource, error) {
	docs, docNums, err := splitDocuments(data, source)
	if err != nil {
		return nil, err
	}

	return parseDocuments(docs, docNums, source)
}

// isList reports whether m is a List, like the output of kubectl get -o
// yaml: "apiVersion: v1, kind: List" with a field items, as for kubectl,
// or another kind that ends with "List" (a typed list like SecretList)
// with a field items and no metadata.name. A custom resource of a kind
// like "AllowList" with a field items has a name: it is a resource, not a
// List.
func isList(m map[string]any) bool {
	kind, _ := m[fieldKind].(string)
	_, hasItems := m["items"]

	if !hasItems || !strings.HasSuffix(kind, "List") {
		return false
	}

	if kind == "List" && m[fieldAPIVersion] == "v1" {
		return true
	}

	metadata, _ := m[fieldMetadata].(map[string]any)

	return isEmptyField(metadata[fieldName])
}

// listItems returns the items of the List m (see isList), or an error if
// they are not a list.
func listItems(m map[string]any) ([]any, error) {
	items, ok := m["items"].([]any)
	if ok {
		return items, nil
	}

	if m["items"] == nil {
		return nil, errors.New(`items is null, not a list of resources: write "items: []" for an empty List`)
	}

	return nil, fmt.Errorf("items is a %s, not a list of resources", yamlTypeName(m["items"]))
}

// parseDocuments is ParseYAML after splitDocuments; docNums[i] is the
// number of docs[i] in the stream.
func parseDocuments(docs []map[string]any, docNums []int, source string) ([]Resource, error) {
	resources := make([]Resource, 0, len(docs))

	// Items of Lists are appended below, with the number of their List.
	docNums = slices.Clone(docNums)

	// Index loop: items of Lists are appended to docs while iterating.
	for i := 0; i < len(docs); i++ {
		m := docs[i]

		if isList(m) {
			items, err := listItems(m)
			if err != nil {
				return nil, fmt.Errorf("document %d in %s%s: %w", docNums[i], SourceLabel(source), describeDoc(m), err)
			}

			for _, item := range items {
				if obj, ok := item.(map[string]any); ok {
					setItemTypeFromList(obj, m)

					docs = append(docs, obj)
					docNums = append(docNums, docNums[i])
				}
			}

			continue
		}

		if _, hasMetadata := m[fieldMetadata]; !hasMetadata {
			continue
		}

		encrypted := isSOPSEncrypted(m)
		if !encrypted {
			err := checkStringFields(m)
			if err == nil {
				err = checkLabelSyntax(m)
			}

			if err != nil {
				return nil, fmt.Errorf("document %d in %s%s: %w", docNums[i], SourceLabel(source), describeDoc(m), err)
			}
		}

		resources = append(resources, Resource{Object: m, Source: source, SOPSEncrypted: encrypted, document: docNums[i]})
	}

	return resources, nil
}

// describeDoc returns " (Kind name)" for an error message, or the part of
// it that is a string.
func describeDoc(m map[string]any) string {
	kind, _ := m[fieldKind].(string)
	metadata, _ := m[fieldMetadata].(map[string]any)
	name, _ := metadata[fieldName].(string)

	parts := make([]string, 0, 2)

	for _, part := range []string{kind, name} {
		if part != "" {
			parts = append(parts, part)
		}
	}

	if len(parts) == 0 {
		return ""
	}

	return " (" + strings.Join(parts, " ") + ")"
}

// checkStringFields reports fields that must be strings but are not, like
// the api-server. YAML 1.1 reads unquoted y, n, yes, no, on, off, true and
// false as booleans and 0755 as a number: "namespace: n" would silently
// make a namespaced resource cluster-scoped. Documents with neither kind
// nor apiVersion (values-like files) are not checked.
func checkStringFields(obj map[string]any) error {
	if obj[fieldKind] == nil && obj[fieldAPIVersion] == nil {
		return nil
	}

	for _, field := range []string{fieldAPIVersion, fieldKind} {
		err := checkString(obj, field, field)
		if err != nil {
			return err
		}
	}

	metadata, ok := obj[fieldMetadata].(map[string]any)
	if !ok {
		return nil
	}

	for _, field := range []string{fieldName, fieldNamespace, fieldGenerateName} {
		err := checkString(metadata, field, fieldMetadata+"."+field)
		if err != nil {
			return err
		}
	}

	for _, field := range []string{fieldLabels, fieldAnnotations} {
		err := checkStringMap(metadata, field)
		if err != nil {
			return err
		}
	}

	return nil
}

// checkStringMap checks that metadata[field] is a map of strings.
func checkStringMap(metadata map[string]any, field string) error {
	value := metadata[field]
	if value == nil {
		return nil
	}

	entries, ok := value.(map[string]any)
	if !ok {
		return fmt.Errorf("%s.%s: %v is a %s, not a map", fieldMetadata, field, value, yamlTypeName(value))
	}

	for _, key := range slices.Sorted(maps.Keys(entries)) {
		err := checkString(entries, key, fieldMetadata+"."+field+"."+key)
		if err != nil {
			return err
		}
	}

	return nil
}

func checkString(m map[string]any, key, path string) error {
	value, ok := m[key]
	if !ok || value == nil {
		return nil
	}

	switch value.(type) {
	case string:
		return nil
	case bool:
		return fmt.Errorf("%s: %v is a boolean, not a string: quote it (YAML 1.1 reads unquoted y, n, yes, no, on, off as booleans)", path, value)
	case int64, float64:
		return fmt.Errorf("%s: %v is a number, not a string: quote it", path, value)
	default:
		return fmt.Errorf("%s: %v is a %s, not a string", path, value, yamlTypeName(value))
	}
}

func yamlTypeName(value any) string {
	switch value.(type) {
	case bool:
		return "boolean"
	case int64, float64:
		return "number"
	case map[string]any:
		return "map"
	case []any:
		return "list"
	default:
		return fmt.Sprintf("%T", value)
	}
}

// setItemTypeFromList sets kind and apiVersion of an item of a typed list
// (e.g. SecretList from the raw API) that has neither, like the decoder of
// kubectl. A generic List has no type to take.
func setItemTypeFromList(item, list map[string]any) {
	listKind, _ := list[fieldKind].(string)
	if listKind == "List" {
		return
	}

	// Only if both are missing or empty: an invalid value (kind: n) is
	// reported by checkStringFields, not replaced.
	if !isEmptyField(item[fieldKind]) || !isEmptyField(item[fieldAPIVersion]) {
		return
	}

	item[fieldKind] = strings.TrimSuffix(listKind, "List")

	if listAPIVersion, ok := list[fieldAPIVersion].(string); ok {
		item[fieldAPIVersion] = listAPIVersion
	}
}

func isEmptyField(value any) bool {
	return value == nil || value == ""
}

// splitDocuments decodes every non-empty document into a map. It also
// returns the 1-based number of each in the stream: documents that hold
// only comments count, so the number is the one a reader counts.
func splitDocuments(data []byte, source string) ([]map[string]any, []int, error) {
	reader := utilyaml.NewYAMLReader(bufio.NewReader(bytes.NewReader(data)))
	label := SourceLabel(source)

	var (
		docs []map[string]any
		nums []int
	)

	for i := 1; ; i++ {
		doc, err := reader.Read()
		if errors.Is(err, io.EOF) {
			return docs, nums, nil
		}

		if err != nil {
			return nil, nil, fmt.Errorf("failed to read document %d in %s: %w", i, label, err)
		}

		jsonDoc, err := yaml.YAMLToJSONStrict(doc)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to parse document %d in %s: %w", i, label, err)
		}

		if bytes.Equal(bytes.TrimSpace(jsonDoc), []byte("null")) {
			continue
		}

		var m map[string]any

		err = utiljson.Unmarshal(jsonDoc, &m)
		if err != nil {
			return nil, nil, fmt.Errorf("document %d in %s is not a YAML map: %w", i, label, err)
		}

		// Documents without metadata, like kustomization.yaml, are
		// skipped later: their numbers do not matter.
		_, hasMetadata := m[fieldMetadata]
		if hasMetadata || isList(m) {
			err = checkNumbers(doc)
			if numErr, ok := errors.AsType[*numberError](err); ok {
				// The line in the file, not in the document.
				numErr.line += docStartLine(data, i) - 1
			}

			if err != nil {
				return nil, nil, fmt.Errorf("document %d in %s: %w", i, label, err)
			}
		}

		docs = append(docs, m)
		nums = append(nums, i)
	}
}

// ReadPaths reads all resources from files, directories (recursively,
// *.yaml and *.yml) and stdin ("-"). Stdin can be combined with files and
// directories, for example to add hand-written manifests to the output of
// "helm template". A file given twice (directly and via its directory) is
// read once, and so is stdin. The resources from stdin come first.
func ReadPaths(inputPaths []string, stdin io.Reader) ([]Resource, error) {
	// Check the paths before reading stdin: a typo should fail at once, not
	// after a slow "helm template" in front of kubenorm has finished.
	files, readStdin, err := collectInputFiles(inputPaths)
	if err != nil {
		return nil, err
	}

	return readFiles(files, readStdin, stdin)
}

// collectInputFiles is collectFiles for inputs, which may include stdin
// ("-"): it returns the files and whether stdin is one of the inputs.
func collectInputFiles(inputPaths []string) ([]string, bool, error) {
	readStdin := slices.Contains(inputPaths, StdinPath)
	paths := slices.DeleteFunc(slices.Clone(inputPaths), func(p string) bool { return p == StdinPath })

	files, err := collectFiles(paths)

	return files, readStdin, err
}

// readFiles reads stdin, if readStdin is set, and the files of
// collectFiles. The resources from stdin come first.
func readFiles(files []string, readStdin bool, stdin io.Reader) ([]Resource, error) {
	var resources []Resource

	if readStdin {
		data, err := io.ReadAll(stdin)
		if err != nil {
			return nil, fmt.Errorf("failed to read stdin: %w", err)
		}

		resources, err = ParseYAML(data, StdinPath)
		if err != nil {
			return nil, err
		}
	}

	// Parsing dominates the runtime, so files are parsed in parallel.
	perFile := make([][]Resource, len(files))

	err := parallelFor(len(files), func(i int) error {
		data, err := os.ReadFile(files[i])
		if err != nil {
			return fmt.Errorf("failed to read file %s: %w", files[i], err)
		}

		perFile[i], err = ParseYAML(data, files[i])

		return err
	})
	if err != nil {
		return nil, err
	}

	for _, parsed := range perFile {
		resources = append(resources, parsed...)
	}

	return resources, nil
}

// collectFiles expands directories to their YAML files and drops files
// that are given twice, also by another path to the same file (see
// fileKey).
func collectFiles(inputPaths []string) ([]string, error) {
	var files []string

	seen := map[string]bool{}

	for _, inputPath := range inputPaths {
		info, err := os.Stat(inputPath)
		if err != nil {
			return nil, fmt.Errorf("failed to inspect %q: %w", inputPath, err)
		}

		found := []string{inputPath}

		if !info.IsDir() && isTemplateFile(inputPath) {
			return nil, templateInputError(inputPath)
		}

		if info.IsDir() {
			found, err = findYAMLFiles(inputPath)
			if err != nil {
				return nil, err
			}
		}

		for _, f := range found {
			key, err := fileKey(f)
			if err != nil {
				return nil, fmt.Errorf("failed to resolve %s: %w", f, err)
			}

			if !seen[key] {
				seen[key] = true

				files = append(files, f)
			}
		}
	}

	return files, nil
}

// findYAMLFiles returns all *.yaml / *.yml files below dirPath, sorted.
// Symlinks to directories are followed, see walkFiles.
func findYAMLFiles(dirPath string) ([]string, error) {
	info, err := os.Stat(dirPath)
	if err != nil {
		return nil, fmt.Errorf("failed to inspect directory %s: %w", dirPath, err)
	}

	if !info.IsDir() {
		return nil, fmt.Errorf("input path %q is not a directory", dirPath)
	}

	var yamlFiles []string

	err = walk.Files(dirPath, nil, func(currentPath string) error {
		if isTemplateFile(currentPath) {
			// Skipping it would drop its resources silently, for example
			// if --template-dir was forgotten.
			return templateInputError(currentPath)
		}

		if isYAMLFile(currentPath) {
			yamlFiles = append(yamlFiles, currentPath)
		}

		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to walk directory %s: %w", dirPath, err)
	}

	sort.Strings(yamlFiles)

	return yamlFiles, nil
}

// isYAMLFile reports whether the file name ends with .yaml or .yml.
func isYAMLFile(filePath string) bool {
	switch strings.ToLower(filepath.Ext(filePath)) {
	case ".yaml", ".yml":
		return true
	default:
		return false
	}
}

// Process applies namespace handling, patches, filters and normalization. Resources
// that are filtered out and SOPS-encrypted documents are dropped. The objects are modified in place.
func (o *Options) Process(resources []Resource) ([]Resource, error) {
	kept, _, _, err := o.process(resources, false)

	return kept, err
}

// Skipped is a resource that Process dropped, with the reason. The embedded
// Skip's String method prints only the reason.
type Skipped struct {
	Skip

	// Resource is not normalized; the namespace options are applied.
	Resource Resource
}

// ProcessSkipped is Process, and also returns the dropped resources:
// SOPS-encrypted documents first, then the resources deleted by patches,
// then the others in input order. See
// SkipCounts to count them.
func (o *Options) ProcessSkipped(resources []Resource) ([]Resource, []Skipped, error) {
	kept, skipped, _, err := o.process(resources, false)

	return kept, skipped, err
}

// candidate is a resource that passed the SOPS check, with its explanation
// (nil unless explaining).
type candidate struct {
	resource    Resource
	tracer      *tracer
	explanation *Explanation
}

// process is Process. With explain set it also returns what happened to
// every resource.
func (o *Options) process(resources []Resource, explain bool) ([]Resource, []Skipped, []Explanation, error) {
	err := o.validate()
	if err != nil {
		return nil, nil, nil, err
	}

	o = o.withCRDRules(resources)
	scope := o.scopeResolver(append(slices.Clone(o.crds), resources...))

	move, err := o.namespaceMove(resources, scope)
	if err != nil {
		return nil, nil, nil, err
	}

	var (
		explanations []*Explanation
		sops         []Skipped
	)

	candidates := make([]candidate, 0, len(resources))

	for i, r := range resources {
		c := candidate{resource: r}
		if explain {
			c.tracer = &tracer{}
			c.explanation = &Explanation{Source: r.Source}
			explanations = append(explanations, c.explanation)
		}

		if r.SOPSEncrypted {
			skip := Skip{Reason: skipReasonSOPS}
			sops = append(sops, Skipped{Resource: r, Skip: skip})

			if explain {
				c.explanation.Path = r.RelPath()
				c.explanation.Dropped = skip.String()
			}

			continue
		}

		o.applyNamespace(r.Unstructured(), scope, move.of(i), c.tracer)

		candidates = append(candidates, c)
	}

	candidates, deleted, err := o.applyOptionPatches(candidates, sops, scope)
	if err != nil {
		return nil, nil, nil, err
	}

	kept, skipped, err := o.filterNormalizeAndCheck(candidates)
	if err != nil {
		return nil, nil, nil, err
	}

	return kept, slices.Concat(sops, deleted, skipped), derefExplanations(explanations), nil
}

// derefExplanations returns the explanations as values.
func derefExplanations(explanations []*Explanation) []Explanation {
	result := make([]Explanation, 0, len(explanations))
	for _, e := range explanations {
		result = append(result, *e)
	}

	return result
}

// filterAndNormalize drops the candidates that a filter skips and
// normalizes the others. Each resource is independent, so this runs in
// parallel; every goroutine only writes its own index.
func (o *Options) filterAndNormalize(candidates []candidate) ([]Resource, []Skipped, error) {
	include := make([]bool, len(candidates))
	skips := make([]Skip, len(candidates))
	unknown := make([][]string, len(candidates))

	err := parallelFor(len(candidates), func(i int) error {
		c := candidates[i]
		r := c.resource

		if c.explanation != nil {
			c.explanation.Path = r.RelPath()
		}

		if skip := o.SkipReason(r.Unstructured(), r.Namespaced()); skip.Reason != "" {
			skips[i] = skip

			if c.explanation != nil {
				c.explanation.Dropped = skip.String()
			}

			return nil
		}

		msgs, err := o.normalize(r.Object, c.tracer)
		if err != nil {
			return fmt.Errorf("%s: %w", describe(r), err)
		}

		for _, msg := range msgs {
			unknown[i] = append(unknown[i], describe(r)+": "+msg)
		}

		if c.explanation != nil {
			c.explanation.Changes = c.tracer.changes
		}

		include[i] = true

		return nil
	})
	if err != nil {
		return nil, nil, err
	}

	err = o.reportUnknownFields(slices.Concat(unknown...))
	if err != nil {
		return nil, nil, err
	}

	kept, skipped := splitCandidates(candidates, include, skips)

	return kept, skipped, nil
}

// splitCandidates returns the included candidates and the skipped ones.
func splitCandidates(candidates []candidate, include []bool, skips []Skip) ([]Resource, []Skipped) {
	kept := make([]Resource, 0, len(candidates))

	var skipped []Skipped

	for i, c := range candidates {
		switch {
		case include[i]:
			kept = append(kept, c.resource)
		case skips[i].Reason != "":
			skipped = append(skipped, Skipped{Resource: c.resource, Skip: skips[i]})
		}
	}

	return kept, skipped
}

func describe(r Resource) string {
	u := r.Unstructured()

	return fmt.Sprintf("%s %s/%s from %s", u.GetKind(), u.GetNamespace(), u.GetName(), SourceLabel(r.Source))
}

// errDuplicate is returned by Render when two resources with different
// content map to the same path.
var errDuplicate = errors.New("two resources map to the same file")

// Rendered maps the relative output path (see RelPath, slash-separated on
// every OS) to the encoded YAML.
type Rendered map[string][]byte

// Render encodes each resource. Two resources with the same path and the
// same encoded content are written once: two components may ship the same
// CRD. Two resources with the same path and different content are an error
// (names like "a:b" and "a_b" that only differ in characters RelPath
// replaces, or two versions of one resource), because one would silently
// overwrite the other.
func Render(resources []Resource, headerLines ...string) (Rendered, error) {
	paths := make([]string, len(resources))

	for i, r := range resources {
		if r.Unstructured().GetName() == "" {
			return nil, fmt.Errorf("%s: metadata.name is missing or not a string (generateName is not supported)", describe(r))
		}

		paths[i] = r.RelPath()
	}

	encoded := make([][]byte, len(resources))

	err := parallelFor(len(resources), func(i int) error {
		var buf bytes.Buffer

		err := Encode(&buf, resources[i].Object, headerLines...)
		if err != nil {
			return fmt.Errorf("%s: %w", describe(resources[i]), err)
		}

		encoded[i] = buf.Bytes()

		return nil
	})
	if err != nil {
		return nil, err
	}

	out := make(Rendered, len(resources))
	sources := make(map[string]string, len(resources))

	for i, rel := range paths {
		if prev, ok := sources[rel]; ok {
			if bytes.Equal(out[rel], encoded[i]) {
				continue
			}

			return nil, fmt.Errorf("%w %s with different content (%s and %s)",
				errDuplicate, rel, SourceLabel(prev), SourceLabel(resources[i].Source))
		}

		sources[rel] = resources[i].Source
		out[rel] = encoded[i]
	}

	return out, nil
}

// WriteStream writes all documents as one multi-document YAML stream, sorted
// by path. Every document starts with "---", so the output of several calls
// can be concatenated into one stream.
func (r Rendered) WriteStream(w io.Writer) error {
	for _, rel := range r.sortedPaths() {
		_, err := io.WriteString(w, "---\n")
		if err != nil {
			return fmt.Errorf("writing separator: %w", err)
		}

		_, err = w.Write(r[rel])
		if err != nil {
			return fmt.Errorf("writing %s: %w", rel, err)
		}
	}

	return nil
}

// sortedPaths returns the keys sorted.
func (r Rendered) sortedPaths() []string {
	paths := make([]string, 0, len(r))
	for p := range r {
		paths = append(paths, p)
	}

	sort.Strings(paths)

	return paths
}

// fileKey identifies a file: its absolute path with symlinks resolved, so
// "dir/a.yaml", "$PWD/dir/a.yaml" and a symlink to it are one file. A path
// that can't be resolved (a broken symlink) keeps its absolute path; reading
// it reports the error.
func fileKey(f string) (string, error) {
	abs, err := filepath.Abs(f)
	if err != nil {
		return "", err //nolint:wrapcheck // the callers name the file
	}

	resolved, err := walk.Resolve(abs)
	if err != nil {
		return abs, nil //nolint:nilerr // see above
	}

	return resolved, nil
}
