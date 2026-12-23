package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guettli/kubenorm/normalize"
)

func TestWriteRendered(t *testing.T) {
	t.Parallel()

	newFile := normalize.Rendered{"ns/ConfigMap/new.yaml": []byte("new\n")}

	for _, tc := range []struct {
		name string
		// outName is the name of dir, "out" if empty.
		outName string
		// suffix is appended to dir for the call, like "/".
		suffix string
		// setup prepares dir, which does not exist yet.
		setup    func(t *testing.T, dir string)
		rendered normalize.Rendered
		mode     outDirMode
		errText  string
		// want: the files below dir afterwards (relative, slash-separated)
		// with their content; nil means "dir as setup left it".
		want map[string]string
	}{
		{name: "missing dir", want: map[string]string{"ns/ConfigMap/new.yaml": "new\n"}},
		{name: "existing dir", setup: mkdirOut, errText: "already exists, use --clean-out-dir"},
		{
			name: "allow existing keeps stale files", setup: dirWithFile("stale.yaml"), mode: outDirMode{allowExisting: true},
			want: map[string]string{"stale.yaml": "x\n", "ns/ConfigMap/new.yaml": "new\n"},
		},
		{name: "clean removes stale files", setup: dirWithFile("stale.yaml"), mode: outDirMode{clean: true}, want: map[string]string{"ns/ConfigMap/new.yaml": "new\n"}},
		{name: "clean refuses other files", setup: dirWithFile("notes.txt"), mode: outDirMode{clean: true}, errText: "--clean-out-dir"},
		{name: "allow existing needs a directory", setup: asFile, mode: outDirMode{allowExisting: true}, errText: "is not a directory"},
		// "kubenorm norm - -o values.yaml --clean-out-dir" replaced the
		// file with a directory.
		{name: "clean refuses a YAML file", outName: "values.yaml", setup: asFile, mode: outDirMode{clean: true}, errText: "it is not a directory"},
		{name: "clean refuses a symlink", setup: asSymlinkToDir, mode: outDirMode{clean: true}, errText: "it is not a directory"},
		// With a trailing slash, Lstat follows the symlink.
		{name: "clean refuses a symlink with a slash", setup: asSymlinkToDir, suffix: "/", mode: outDirMode{clean: true}, errText: "it is not a directory"},
		{name: "clean with a slash", setup: dirWithFile("stale.yaml"), suffix: "/", mode: outDirMode{clean: true}, want: map[string]string{"ns/ConfigMap/new.yaml": "new\n"}},
		{
			// The second file can't be created below the first one: the
			// old tree must stay, without a half-written new one.
			name: "clean keeps the old tree on failure", setup: dirWithFile("stale.yaml"), mode: outDirMode{clean: true},
			rendered: normalize.Rendered{"a.yaml": []byte("a\n"), "a.yaml/b.yaml": []byte("b\n")},
			errText:  "failed to create directory",
		},
		{
			name: "missing dir is not created on failure", rendered: normalize.Rendered{"a.yaml": []byte("a\n"), "a.yaml/b.yaml": []byte("b\n")},
			errText: "failed to create directory",
		},
		{
			// A tree written by another version of kubenorm differs in
			// the header only.
			name: "allow existing ignores the version header", setup: dirWithFile("ns/ConfigMap/new.yaml", "# "+versionHeaderPrefix+"v1.0.0\nnew\n"),
			mode:     outDirMode{allowExisting: true},
			rendered: normalize.Rendered{"ns/ConfigMap/new.yaml": []byte("# " + versionHeaderPrefix + "v2.0.0\nnew\n")},
			want:     map[string]string{"ns/ConfigMap/new.yaml": "# " + versionHeaderPrefix + "v1.0.0\nnew\n"},
		},
		{
			name: "allow existing fails on other content", setup: dirWithFile("ns/ConfigMap/new.yaml", "# "+versionHeaderPrefix+"v1.0.0\nold\n"),
			mode:     outDirMode{allowExisting: true},
			rendered: normalize.Rendered{"ns/ConfigMap/new.yaml": []byte("# " + versionHeaderPrefix + "v2.0.0\nnew\n")},
			errText:  "file exists with different content",
		},
		{
			name: "kustomization in a new dir", mode: outDirMode{kustomization: true},
			rendered: normalize.Rendered{"b/x.yaml": []byte("b\n"), "a/x.yaml": []byte("a\n"), versionFile: []byte("# v\n")},
			want:     map[string]string{"a/x.yaml": "a\n", "b/x.yaml": "b\n", versionFile: "# v\n", kustomizationFile: wantKustomization("a/x.yaml", "b/x.yaml")},
		},
		{
			name: "clean with kustomization lists the new tree only", setup: dirWithFile("stale.yaml"), mode: outDirMode{clean: true, kustomization: true},
			want: map[string]string{"ns/ConfigMap/new.yaml": "new\n", kustomizationFile: wantKustomization("ns/ConfigMap/new.yaml")},
		},
		{
			name: "clean replaces a kustomization", setup: dirWithFile(kustomizationFile), mode: outDirMode{clean: true, kustomization: true},
			want: map[string]string{"ns/ConfigMap/new.yaml": "new\n", kustomizationFile: wantKustomization("ns/ConfigMap/new.yaml")},
		},
		{
			name: "clean without kustomization removes it", setup: dirWithFile(kustomizationFile), mode: outDirMode{clean: true},
			want: map[string]string{"ns/ConfigMap/new.yaml": "new\n"},
		},
		{
			name: "clean with kustomization keeps the old tree on failure", setup: dirWithFile(kustomizationFile, "old\n"),
			mode:     outDirMode{clean: true, kustomization: true},
			rendered: normalize.Rendered{"a.yaml": []byte("a\n"), "a.yaml/b.yaml": []byte("b\n")},
			errText:  "failed to create directory",
		},
		{
			name: "allow existing kustomization lists old files", setup: dirWithFile("stale.yaml"), mode: outDirMode{allowExisting: true, kustomization: true},
			want: map[string]string{"stale.yaml": "x\n", "ns/ConfigMap/new.yaml": "new\n", kustomizationFile: wantKustomization("ns/ConfigMap/new.yaml", "stale.yaml")},
		},
		{
			name: "allow existing replaces its kustomization", setup: dirWithFile(kustomizationFile, kustomizationMarker+"\nresources: [gone.yaml]\n"),
			mode: outDirMode{allowExisting: true, kustomization: true},
			want: map[string]string{"ns/ConfigMap/new.yaml": "new\n", kustomizationFile: wantKustomization("ns/ConfigMap/new.yaml")},
		},
		{
			name: "allow existing refuses a kustomization of others", setup: dirWithFile(kustomizationFile),
			mode: outDirMode{allowExisting: true, kustomization: true}, errText: "was not written by kubenorm",
		},
		{
			name: "allow existing kustomization skips the version file", setup: dirWithFile(versionFile, versionFileOf("v1")),
			mode: outDirMode{allowExisting: true, kustomization: true},
			want: map[string]string{versionFile: versionFileOf("v1"), "ns/ConfigMap/new.yaml": "new\n", kustomizationFile: wantKustomization("ns/ConfigMap/new.yaml")},
		},
		{
			// --allow-existing-out-dir without the directory: a new tree.
			name: "allow existing kustomization in a new dir", mode: outDirMode{allowExisting: true, kustomization: true},
			want: map[string]string{"ns/ConfigMap/new.yaml": "new\n", kustomizationFile: wantKustomization("ns/ConfigMap/new.yaml")},
		},
		{
			// A subdirectory with a kustomization of kubenorm is listed as
			// a directory, like Flux does; a ConfigMap "kustomization" is
			// a resource; *.yml is not written by kubenorm.
			name: "allow existing kustomization lists kustomized directories",
			setup: dirWithFiles(map[string]string{
				"sub/" + kustomizationFile:        wantKustomization("ns/ConfigMap/a.yaml"),
				"sub/" + versionFile:              versionFileOf("v1"),
				"sub/ns/ConfigMap/a.yaml":         "a\n",
				"sub/deeper/" + kustomizationFile: wantKustomization(),
				"ns/ConfigMap/kustomization.yaml": "cm\n",
				"other.yml":                       "o\n",
				"foreign/" + kustomizationFile:    "k\n",
			}),
			mode: outDirMode{allowExisting: true, kustomization: true},
			want: map[string]string{
				"sub/" + kustomizationFile:        wantKustomization("ns/ConfigMap/a.yaml"),
				"sub/" + versionFile:              versionFileOf("v1"),
				"sub/ns/ConfigMap/a.yaml":         "a\n",
				"sub/deeper/" + kustomizationFile: wantKustomization(),
				"ns/ConfigMap/kustomization.yaml": "cm\n",
				"other.yml":                       "o\n",
				"foreign/" + kustomizationFile:    "k\n",
				"ns/ConfigMap/new.yaml":           "new\n",
				kustomizationFile:                 wantKustomization("foreign/kustomization.yaml", "ns/ConfigMap/kustomization.yaml", "ns/ConfigMap/new.yaml", "sub"),
			},
		},
		{
			// --allow-empty: still a valid kustomization.
			name: "empty kustomization", mode: outDirMode{kustomization: true}, rendered: normalize.Rendered{},
			want: map[string]string{kustomizationFile: kustomizationMarker + "\napiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources: []\n"},
		},
		{
			// Nothing else written: the version file of another version
			// still names the version that wrote the files.
			name: "allow existing keeps the version file", setup: dirWithFile(versionFile, versionFileOf("v1")),
			mode:     outDirMode{allowExisting: true},
			rendered: normalize.Rendered{versionFile: []byte(versionFileOf("v2"))},
			want:     map[string]string{versionFile: versionFileOf("v1")},
		},
		{
			name: "allow existing rewrites the version file", setup: dirWithFile(versionFile, versionFileOf("v1")),
			mode:     outDirMode{allowExisting: true},
			rendered: normalize.Rendered{versionFile: []byte(versionFileOf("v2")), "ns/ConfigMap/new.yaml": []byte("new\n")},
			want:     map[string]string{versionFile: versionFileOf("v2"), "ns/ConfigMap/new.yaml": "new\n"},
		},
		{
			name: "allow existing writes a missing version file", setup: mkdirOut,
			mode:     outDirMode{allowExisting: true},
			rendered: normalize.Rendered{versionFile: []byte(versionFileOf("v2"))},
			want:     map[string]string{versionFile: versionFileOf("v2")},
		},
		{
			name: "allow existing refuses a version file of others", setup: dirWithFile(versionFile),
			mode:     outDirMode{allowExisting: true},
			rendered: normalize.Rendered{versionFile: []byte(versionFileOf("v2")), "ns/ConfigMap/new.yaml": []byte("new\n")},
			errText:  "was not written by kubenorm",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			outName := tc.outName
			if outName == "" {
				outName = "out"
			}

			parent := t.TempDir()
			dir := filepath.Join(parent, outName)

			if tc.setup != nil {
				tc.setup(t, dir)
			}

			before := listTree(t, parent)

			rendered := tc.rendered
			if rendered == nil {
				rendered = newFile
			}

			err := writeRendered(rendered, dir+tc.suffix, tc.mode)

			switch {
			case tc.errText != "":
				if err == nil || !strings.Contains(err.Error(), tc.errText) {
					t.Fatalf("got %v, want %q", err, tc.errText)
				}

				// Nothing changed, no temporary directory is left.
				assertTree(t, parent, before)

				return
			case err != nil:
				t.Fatal(err)
			}

			assertTree(t, dir, tc.want)
			assertTree(t, parent, prefixed(outName+"/", tc.want))
		})
	}
}

// listTree returns the files below dir (slash-separated) with their
// content; a symlink as "-> target".
func listTree(t *testing.T, dir string) map[string]string {
	t.Helper()

	fsys := os.DirFS(dir)
	tree := map[string]string{}

	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}

		var content []byte

		if d.Type()&fs.ModeSymlink != 0 {
			target, linkErr := fs.ReadLink(fsys, p)
			content, err = []byte("-> "+target), linkErr
		} else {
			content, err = fs.ReadFile(fsys, p)
		}

		if err != nil {
			t.Fatal(err)
		}

		tree[p] = string(content)

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	return tree
}

func assertTree(t *testing.T, dir string, want map[string]string) {
	t.Helper()

	got := listTree(t, dir)
	if len(got) != len(want) {
		t.Fatalf("files below %s: got %v, want %v", dir, got, want)
	}

	for rel, content := range want {
		if got[rel] != content {
			t.Fatalf("%s: got %q, want %q (all: %v)", rel, got[rel], content, got)
		}
	}
}

func prefixed(prefix string, tree map[string]string) map[string]string {
	out := make(map[string]string, len(tree))
	for rel, content := range tree {
		out[prefix+rel] = content
	}

	return out
}

func mkdirOut(t *testing.T, dir string) {
	t.Helper()

	err := os.Mkdir(dir, 0o755)
	if err != nil {
		t.Fatal(err)
	}
}

// dirWithFile creates the directory with the file name, with the content
// "x\n" or the given one.
func dirWithFile(name string, content ...string) func(t *testing.T, dir string) {
	return func(t *testing.T, dir string) {
		t.Helper()
		mkdirOut(t, dir)
		writeFile(t, filepath.Join(dir, filepath.FromSlash(name)), append(content, "x\n")[0])
	}
}

func asFile(t *testing.T, dir string) {
	t.Helper()
	writeFile(t, dir, "x\n")
}

func asSymlinkToDir(t *testing.T, dir string) {
	t.Helper()

	target := filepath.Join(filepath.Dir(dir), "target")
	mkdirOut(t, target)

	err := os.Symlink("target", dir)
	if err != nil {
		skipOrFail(t, "symlinks not supported:", err)
	}
}

// skipOrFail skips a test that needs what the system can't do, like
// symlinks without the privilege on Windows, but fails in CI, where a skip
// would go unnoticed.
func skipOrFail(t *testing.T, args ...any) {
	t.Helper()

	if os.Getenv("CI") != "" {
		t.Fatal(args...)
	}

	t.Skip(args...)
}

func TestWithoutVersionHeader(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ in, want string }{
		{"# " + versionHeaderPrefix + "v1\na: b\n", "a: b\n"},
		{"# other comment\na: b\n", "# other comment\na: b\n"},
		{"a: b\n", "a: b\n"},
	} {
		got := string(withoutVersionHeader([]byte(tc.in)))
		if got != tc.want {
			t.Errorf("withoutVersionHeader(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestCheckNotWorkingDir(t *testing.T) {
	t.Parallel()

	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}

	for _, dir := range []string{".", "..", wd, filepath.Dir(wd)} {
		err := checkNotWorkingDir(dir, dir)
		if err == nil || !strings.Contains(err.Error(), "refusing to replace the working directory") {
			t.Errorf("%s: got %v", dir, err)
		}
	}

	for _, dir := range []string{t.TempDir(), "testdata"} {
		err := checkNotWorkingDir(dir, dir)
		if err != nil {
			t.Errorf("%s: %v", dir, err)
		}
	}
}

// A failed swap that can't restore the old tree names where it is.
func TestOldTreeError(t *testing.T) {
	t.Parallel()

	err := error(&oldTreeError{path: "/x/.out.kubenorm-1/old", err: errors.New("rename failed")})
	if got := err.Error(); got != "rename failed; the old tree is in /x/.out.kubenorm-1/old, move it back" {
		t.Fatal(got)
	}
}

// wantKustomization is the kustomizationFile of the resource files paths.
func wantKustomization(paths ...string) string {
	var b strings.Builder

	b.WriteString(kustomizationMarker + "\napiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources:\n")

	for _, p := range paths {
		b.WriteString("- " + p + "\n")
	}

	return b.String()
}

// versionFileOf is the versionFile of the kubenorm version.
func versionFileOf(version string) string {
	return "# " + versionHeaderPrefix + version + "\n# " + versionFileNote + "\n"
}

// dirWithFiles creates the directory with the files (slash-separated
// relative paths) and their content.
func dirWithFiles(files map[string]string) func(t *testing.T, dir string) {
	return func(t *testing.T, dir string) {
		t.Helper()
		mkdirOut(t, dir)

		for name, content := range files {
			writeFile(t, filepath.Join(dir, filepath.FromSlash(name)), content)
		}
	}
}
