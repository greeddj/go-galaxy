package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/greeddj/go-galaxy/internal/galaxy/helpers"
)

// TestLoadProjectRegistryRejectsCorruptFile pins that an undecodable registry is
// ErrCorruptProjectRegistry rather than an empty registry, which would make
// cleanup see nothing as reachable and delete everything.
func TestLoadProjectRegistryRejectsCorruptFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeRegistryFile(t, dir, []byte("{invalid"))

	_, err := LoadProjectRegistry(dir)
	if !errors.Is(err, helpers.ErrCorruptProjectRegistry) {
		t.Fatalf("expected ErrCorruptProjectRegistry, got %v", err)
	}
}

// TestLoadProjectRegistryRejectsTruncatedFile covers a non-empty but
// truncated JSON payload, distinct from the wholly-invalid case above.
func TestLoadProjectRegistryRejectsTruncatedFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeRegistryFile(t, dir, []byte(`{"projects": {"foo": {"last_run": "2024-01-02T03:04:05Z"`))

	_, err := LoadProjectRegistry(dir)
	if !errors.Is(err, helpers.ErrCorruptProjectRegistry) {
		t.Fatalf("expected ErrCorruptProjectRegistry, got %v", err)
	}
}

// TestLoadProjectRegistryMissingFileReturnsEmpty is a regression guard: a
// cache directory that has never recorded a project must still return an
// empty, initialized registry with a nil error.
func TestLoadProjectRegistryMissingFileReturnsEmpty(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	registry, err := LoadProjectRegistry(dir)
	if err != nil {
		t.Fatalf("expected nil error for a missing registry file, got %v", err)
	}
	if registry == nil || registry.Projects == nil {
		t.Fatalf("expected an initialized empty registry, got %#v", registry)
	}
	if len(registry.Projects) != 0 {
		t.Fatalf("expected no projects, got %#v", registry.Projects)
	}
}

// TestLoadProjectRegistryRestoresANullProjectsMap pins that a registry holding
// an explicit JSON null under projects still loads with a non-nil map; the
// populated subtest is the control that the fixture reaches the decode at all.
func TestLoadProjectRegistryRestoresANullProjectsMap(t *testing.T) {
	t.Parallel()

	t.Run("explicit null projects map", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		writeRegistryFile(t, dir, []byte(`{"projects": null}`))

		registry, err := LoadProjectRegistry(dir)
		if err != nil {
			t.Fatalf("expected nil error for a null projects map, got %v", err)
		}
		if registry == nil || registry.Projects == nil {
			t.Fatalf("expected an initialized registry, got %#v", registry)
		}
		if len(registry.Projects) != 0 {
			t.Fatalf("expected no projects, got %#v", registry.Projects)
		}
	})

	t.Run("populated projects map", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		writeRegistryFile(t, dir, []byte(`{"projects": {"/p": {"requirements_file": "/p/requirements.yml", `+
			`"collections_path": "/p/collections", "last_run": "2024-01-02T03:04:05Z"}}}`))

		registry, err := LoadProjectRegistry(dir)
		if err != nil {
			t.Fatalf("expected nil error for a populated registry, got %v", err)
		}
		record, ok := registry.Projects["/p"]
		if !ok {
			t.Fatalf("expected an entry under /p, got %#v", registry.Projects)
		}
		if record.RequirementsFile != "/p/requirements.yml" {
			t.Fatalf("expected the decoded requirements file, got %q", record.RequirementsFile)
		}
	})
}

// writeRegistryFile writes raw bytes at the project registry path under
// dir, failing the test on error.
func writeRegistryFile(t *testing.T, dir string, data []byte) {
	t.Helper()
	path := filepath.Join(dir, helpers.StoreDBProjects)
	if err := os.WriteFile(path, data, helpers.FileMod); err != nil {
		t.Fatalf("failed to write %s: %v", path, err)
	}
}

// TestLoadProjectRegistryWithoutRolesPathDecodesEmpty pins that a record with
// no roles_path key decodes with RolesPath "", which cleanup reads as "do not
// scan": the unversioned registry's only migration path, and a conservative one.
func TestLoadProjectRegistryWithoutRolesPathDecodesEmpty(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeRegistryFile(t, dir, []byte(`{"projects": {"/p": {"requirements_file": "/p/requirements.yml", `+
		`"collections_path": "/p/collections", "last_run": "2024-01-02T03:04:05Z"}}}`))

	registry, err := LoadProjectRegistry(dir)
	if err != nil {
		t.Fatalf("LoadProjectRegistry: %v", err)
	}
	record, ok := registry.Projects["/p"]
	if !ok {
		t.Fatalf("expected an entry under /p, got %#v", registry.Projects)
	}
	if record.RolesPath != "" {
		t.Fatalf("RolesPath = %q, want empty for a record written without one", record.RolesPath)
	}
	if record.CollectionsPath != "/p/collections" {
		t.Fatalf("CollectionsPath = %q, want /p/collections", record.CollectionsPath)
	}
}

// TestRecordProjectWritesRolesPath proves RecordProject resolves an install's
// roles path by the collections path's rule - relative made absolute against
// the working directory, absolute kept - and that it survives a reload.
func TestRecordProjectWritesRolesPath(t *testing.T) {
	t.Parallel()

	t.Run("relative", func(t *testing.T) {
		t.Parallel()
		cacheDir := t.TempDir()
		projectDir := t.TempDir()
		reqPath := filepath.Join(projectDir, "requirements.yml")

		run := ProjectRun{RequirementsFile: reqPath, CollectionsPath: "collections", RolesPath: "roles", Installs: true}
		if err := RecordProject(cacheDir, run); err != nil {
			t.Fatalf("RecordProject: %v", err)
		}
		record := mustLoadProjectRecord(t, cacheDir, projectDir)
		if want := mustAbs(t, "roles"); record.RolesPath != want {
			t.Fatalf("RolesPath = %q, want %q", record.RolesPath, want)
		}
		if want := mustAbs(t, "collections"); record.CollectionsPath != want {
			t.Fatalf("CollectionsPath = %q, want %q", record.CollectionsPath, want)
		}
	})

	t.Run("absolute", func(t *testing.T) {
		t.Parallel()
		cacheDir := t.TempDir()
		projectDir := t.TempDir()
		rolesDir := t.TempDir()
		reqPath := filepath.Join(projectDir, "requirements.yml")

		run := ProjectRun{RequirementsFile: reqPath, CollectionsPath: "collections", RolesPath: rolesDir, Installs: true}
		if err := RecordProject(cacheDir, run); err != nil {
			t.Fatalf("RecordProject: %v", err)
		}
		if record := mustLoadProjectRecord(t, cacheDir, projectDir); record.RolesPath != rolesDir {
			t.Fatalf("RolesPath = %q, want %q", record.RolesPath, rolesDir)
		}
	})
}

// TestRecordProjectWithoutRolesPathStaysLegacyShape pins that omitempty keeps a
// collections-only record, requirements_files aside, byte-identical to the
// shape older binaries wrote, which they still decode.
func TestRecordProjectWithoutRolesPathStaysLegacyShape(t *testing.T) {
	t.Parallel()
	cacheDir := t.TempDir()
	projectDir := t.TempDir()
	reqPath := filepath.Join(projectDir, "requirements.yml")

	if err := RecordProject(cacheDir, ProjectRun{RequirementsFile: reqPath, CollectionsPath: "collections", Installs: true}); err != nil {
		t.Fatalf("RecordProject: %v", err)
	}
	record := mustLoadProjectRecord(t, cacheDir, projectDir)
	if record.RolesPath != "" {
		t.Fatalf("RolesPath = %q, want empty", record.RolesPath)
	}

	if want := []string{reqPath}; !slices.Equal(record.RequirementsFiles, want) {
		t.Fatalf("RequirementsFiles = %q, want %q", record.RequirementsFiles, want)
	}

	// legacyRecord is the record's shape before RolesPath existed, tag for
	// tag; the two encodings must agree byte for byte once the list is set aside.
	type legacyRecord struct {
		LastRun          time.Time `json:"last_run"`
		RequirementsFile string    `json:"requirements_file"`
		CollectionsPath  string    `json:"collections_path"`
	}
	withoutList := record
	withoutList.RequirementsFiles = nil
	got, err := json.Marshal(withoutList)
	if err != nil {
		t.Fatalf("marshal record: %v", err)
	}
	want, err := json.Marshal(legacyRecord{
		LastRun:          record.LastRun,
		RequirementsFile: record.RequirementsFile,
		CollectionsPath:  record.CollectionsPath,
	})
	if err != nil {
		t.Fatalf("marshal legacy record: %v", err)
	}
	if string(got) != string(want) {
		t.Fatalf("a collections-only record changed shape:\n got %s\nwant %s", got, want)
	}
	if bytes.Contains(got, []byte("roles_path")) {
		t.Fatalf("a collections-only record carries roles_path: %s", got)
	}
}

// mustLoadProjectRecord reloads the registry under cacheDir and returns the
// record keyed by projectDir, failing the test when it is absent.
func mustLoadProjectRecord(t *testing.T, cacheDir, projectDir string) ProjectRecord {
	t.Helper()
	registry, err := LoadProjectRegistry(cacheDir)
	if err != nil {
		t.Fatalf("LoadProjectRegistry: %v", err)
	}
	record, ok := registry.Projects[projectDir]
	if !ok {
		t.Fatalf("no record under %q, got %#v", projectDir, registry.Projects)
	}
	return record
}

// TestNewProjectRecordKeysGalaxyTOMLByItsDirectory pins that a galaxy.toml
// project is keyed by its directory like a requirements.yml one and records
// the TOML file's own path in requirements_file, the one field cleanup reads.
func TestNewProjectRecordKeysGalaxyTOMLByItsDirectory(t *testing.T) {
	t.Parallel()
	key, record := NewProjectRecord(ProjectRun{RequirementsFile: "/p/galaxy.toml", CollectionsPath: "collections", Installs: true})
	if key != "/p" {
		t.Fatalf("key = %q, want /p", key)
	}
	if record.RequirementsFile != "/p/galaxy.toml" {
		t.Fatalf("RequirementsFile = %q, want /p/galaxy.toml", record.RequirementsFile)
	}
	if want := mustAbs(t, "collections"); record.CollectionsPath != want {
		t.Fatalf("CollectionsPath = %q, want %q, the working directory's and not /p's", record.CollectionsPath, want)
	}
}

// TestRecordProjectOneRecordPerDirectory pins that galaxy.toml and
// requirements.yml in one directory share one registry entry: the later run
// names the latest file, and both are remembered while both exist.
func TestRecordProjectOneRecordPerDirectory(t *testing.T) {
	t.Parallel()
	cacheDir := t.TempDir()
	projectDir := t.TempDir()
	tomlPath := filepath.Join(projectDir, "galaxy.toml")
	yamlPath := filepath.Join(projectDir, "requirements.yml")
	for _, path := range []string{tomlPath, yamlPath} {
		if err := os.WriteFile(path, []byte("collections: []\n"), helpers.FileMod); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}

	if err := RecordProject(cacheDir, ProjectRun{RequirementsFile: tomlPath}); err != nil {
		t.Fatalf("RecordProject (galaxy.toml): %v", err)
	}
	if got := mustLoadProjectRecord(t, cacheDir, projectDir).RequirementsFile; got != tomlPath {
		t.Fatalf("RequirementsFile = %q, want %q", got, tomlPath)
	}
	if err := RecordProject(cacheDir, ProjectRun{RequirementsFile: yamlPath}); err != nil {
		t.Fatalf("RecordProject (requirements.yml): %v", err)
	}
	registry, err := LoadProjectRegistry(cacheDir)
	if err != nil {
		t.Fatalf("LoadProjectRegistry: %v", err)
	}
	if len(registry.Projects) != 1 {
		t.Fatalf("registry holds %d projects, want 1: %#v", len(registry.Projects), registry.Projects)
	}
	if got := registry.Projects[projectDir].RequirementsFile; got != yamlPath {
		t.Fatalf("RequirementsFile = %q, want the later %q", got, yamlPath)
	}
	if got, want := registry.Projects[projectDir].RequirementsFiles, []string{tomlPath, yamlPath}; !slices.Equal(got, want) {
		t.Fatalf("RequirementsFiles = %q, want both files, sorted: %q", got, want)
	}
}

// TestLoadProjectRegistryNamesItsFile pins Location, which cleanup's hints
// name: the registry path under cacheDir whether or not the file exists yet,
// and never a key in the bytes RecordProject writes.
func TestLoadProjectRegistryNamesItsFile(t *testing.T) {
	t.Parallel()
	cacheDir := t.TempDir()
	want := filepath.Join(cacheDir, helpers.StoreDBProjects)

	registry, err := LoadProjectRegistry(cacheDir)
	if err != nil {
		t.Fatalf("LoadProjectRegistry (absent): %v", err)
	}
	if registry.Location != want {
		t.Fatalf("Location (absent) = %q, want %q", registry.Location, want)
	}
	if err := RecordProject(cacheDir, ProjectRun{RequirementsFile: filepath.Join(t.TempDir(), "requirements.yml")}); err != nil {
		t.Fatalf("RecordProject: %v", err)
	}
	registry, err = LoadProjectRegistry(cacheDir)
	if err != nil {
		t.Fatalf("LoadProjectRegistry (written): %v", err)
	}
	if registry.Location != want {
		t.Fatalf("Location (written) = %q, want %q", registry.Location, want)
	}
	data, err := os.ReadFile(want) // #nosec G304 -- want is built from this test's own t.TempDir
	if err != nil {
		t.Fatalf("read registry: %v", err)
	}
	if bytes.Contains(bytes.ToLower(data), []byte("location")) {
		t.Fatalf("the registry file carries its own location: %s", data)
	}
}

// TestRecordKeepsOnlyEarlierFilesThatStillExist pins the merge rule row by
// row: an earlier regular file is kept, a vanished one or one that is no
// longer a regular file is dropped, and a repeat of the latest is one entry.
func TestRecordKeepsOnlyEarlierFilesThatStillExist(t *testing.T) {
	t.Parallel()
	projectDir := t.TempDir()
	latest := filepath.Join(projectDir, "requirements.yml")
	kept := filepath.Join(projectDir, "requirements-dev.yml")
	for _, path := range []string{latest, kept} {
		if err := os.WriteFile(path, []byte("collections: []\n"), helpers.FileMod); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
	vanished := filepath.Join(projectDir, "requirements-old.yml")
	directory := filepath.Join(projectDir, "dir.yml")
	if err := os.Mkdir(directory, helpers.DirMod); err != nil {
		t.Fatalf("mkdir %s: %v", directory, err)
	}

	registry := &ProjectRegistry{Projects: map[string]ProjectRecord{
		projectDir: {RequirementsFile: vanished, RequirementsFiles: []string{directory, kept, latest, vanished}},
	}}
	registry.Record(ProjectRun{RequirementsFile: latest})

	want := []string{kept, latest}
	if got := registry.Projects[projectDir].RequirementsFiles; !slices.Equal(got, want) {
		t.Fatalf("RequirementsFiles = %q, want %q", got, want)
	}
	if got := registry.Projects[projectDir].RequirementsFile; got != latest {
		t.Fatalf("RequirementsFile = %q, want the latest %q", got, latest)
	}
}

// TestRecordKeepsAnEarlierFileStatCannotJudge pins the conservative side of
// the merge: a file under a directory this process may not search fails Stat
// with permission denied, not absence, and stays. Root searches it, so skip.
func TestRecordKeepsAnEarlierFileStatCannotJudge(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root searches a mode-000 directory")
	}
	projectDir := t.TempDir()
	latest := filepath.Join(projectDir, "requirements.yml")
	sealed := filepath.Join(projectDir, "sealed")
	if err := os.Mkdir(sealed, helpers.DirMod); err != nil {
		t.Fatalf("mkdir %s: %v", sealed, err)
	}
	hidden := filepath.Join(sealed, "requirements.yml")
	if err := os.WriteFile(hidden, []byte("collections: []\n"), helpers.FileMod); err != nil {
		t.Fatalf("write %s: %v", hidden, err)
	}
	if err := os.Chmod(sealed, 0o000); err != nil {
		t.Fatalf("chmod %s: %v", sealed, err)
	}
	//nolint:gosec // G302: helpers.DirMod is a directory mode.
	t.Cleanup(func() { _ = os.Chmod(sealed, helpers.DirMod) })
	if _, err := os.Stat(hidden); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("Stat(%s) = %v, want a permission error for the fixture to mean anything", hidden, err)
	}

	registry := &ProjectRegistry{Projects: map[string]ProjectRecord{
		projectDir: {RequirementsFile: latest, RequirementsFiles: []string{hidden, latest}},
	}}
	registry.Record(ProjectRun{RequirementsFile: latest})

	if got, want := registry.Projects[projectDir].RequirementsFiles, []string{latest, hidden}; !slices.Equal(got, want) {
		t.Fatalf("RequirementsFiles = %q, want %q", got, want)
	}
}

// TestRecordFoldsALegacyRecordsFile pins that a record written before the list
// existed contributes its requirements_file to the merge like any listed file,
// so the first record by this binary forgets nothing an older one knew.
func TestRecordFoldsALegacyRecordsFile(t *testing.T) {
	t.Parallel()
	cacheDir := t.TempDir()
	projectDir := t.TempDir()
	legacy := filepath.Join(projectDir, "galaxy.toml")
	latest := filepath.Join(projectDir, "requirements.yml")
	for _, path := range []string{legacy, latest} {
		if err := os.WriteFile(path, []byte("collections: []\n"), helpers.FileMod); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
	data, err := json.Marshal(map[string]any{"projects": map[string]any{projectDir: map[string]any{
		"requirements_file": legacy, "collections_path": filepath.Join(projectDir, "collections"),
		"last_run": "2024-01-02T03:04:05Z",
	}}})
	if err != nil {
		t.Fatalf("marshal legacy registry: %v", err)
	}
	writeRegistryFile(t, cacheDir, data)

	if err := RecordProject(cacheDir, ProjectRun{RequirementsFile: latest}); err != nil {
		t.Fatalf("RecordProject: %v", err)
	}
	if got, want := mustLoadProjectRecord(t, cacheDir, projectDir).RequirementsFiles, []string{legacy, latest}; !slices.Equal(got, want) {
		t.Fatalf("RequirementsFiles = %q, want %q", got, want)
	}
}

// TestProjectRecordFiles pins how a record reads: the list and the latest file
// together, sorted and deduplicated, so a record written without the list is
// its one file and a list out of step with requirements_file loses nothing.
func TestProjectRecordFiles(t *testing.T) {
	t.Parallel()
	rows := []struct {
		name   string
		record ProjectRecord
		want   []string
	}{
		{name: "a record written before the list", record: ProjectRecord{RequirementsFile: "/p/a.yml"}, want: []string{"/p/a.yml"}},
		{
			name:   "a list holding the latest file",
			record: ProjectRecord{RequirementsFile: "/p/b.yml", RequirementsFiles: []string{"/p/a.yml", "/p/b.yml"}},
			want:   []string{"/p/a.yml", "/p/b.yml"},
		},
		{
			name:   "a list missing the latest file",
			record: ProjectRecord{RequirementsFile: "/p/c.yml", RequirementsFiles: []string{"/p/b.yml", "/p/a.yml"}},
			want:   []string{"/p/a.yml", "/p/b.yml", "/p/c.yml"},
		},
		{name: "an empty record", record: ProjectRecord{}, want: []string{}},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			if got := row.record.Files(); !slices.Equal(got, row.want) {
				t.Fatalf("Files() = %q, want %q", got, row.want)
			}
		})
	}
}

// mustAbs is filepath.Abs(p) against this process's working directory,
// failing the test on error.
func mustAbs(t *testing.T, p string) string {
	t.Helper()
	abs, err := filepath.Abs(p)
	if err != nil {
		t.Fatalf("Abs(%q): %v", p, err)
	}
	return abs
}

// TestRecordTakesInstallPathsOnlyFromAnInstall pins that lock and warm, which
// write no install tree, give a record they create no paths and leave an
// earlier install's as recorded, while the next install replaces both.
func TestRecordTakesInstallPathsOnlyFromAnInstall(t *testing.T) {
	t.Parallel()
	projectDir := t.TempDir()
	reqPath := filepath.Join(projectDir, "requirements.yml")
	collectionsDir, rolesDir := t.TempDir(), t.TempDir()
	notInstalling := ProjectRun{RequirementsFile: reqPath, CollectionsPath: t.TempDir(), RolesPath: t.TempDir()}
	registry := &ProjectRegistry{}

	registry.Record(notInstalling)
	if got := registry.Projects[projectDir]; got.CollectionsPath != "" || got.RolesPath != "" {
		t.Fatalf("a record lock or warm created carries install paths: %+v", got)
	}
	registry.Record(ProjectRun{RequirementsFile: reqPath, CollectionsPath: collectionsDir, RolesPath: rolesDir, Installs: true})
	registry.Record(notInstalling)
	if got := registry.Projects[projectDir]; got.CollectionsPath != collectionsDir || got.RolesPath != rolesDir {
		t.Fatalf("after lock or warm: %+v, want the install's %q and %q kept", got, collectionsDir, rolesDir)
	}
	registry.Record(ProjectRun{RequirementsFile: reqPath, CollectionsPath: collectionsDir, Installs: true})
	if got := registry.Projects[projectDir]; got.CollectionsPath != collectionsDir || got.RolesPath != "" {
		t.Fatalf("after an install with no roles path: %+v, want %q and no roles path", got, collectionsDir)
	}
}

// TestRecordProjectResolvesInstallPathsAgainstTheWorkingDirectory is `install
// -r sub/requirements.yml` run from sub's parent: the record names the trees
// install wrote under the parent, not under sub. Not parallel: t.Chdir.
func TestRecordProjectResolvesInstallPathsAgainstTheWorkingDirectory(t *testing.T) {
	parent := physicalTempDir(t)
	projectDir := filepath.Join(parent, "sub")
	cacheDir := t.TempDir()
	t.Chdir(parent)

	run := ProjectRun{
		RequirementsFile: filepath.Join("sub", "requirements.yml"),
		CollectionsPath:  ".collections",
		RolesPath:        ".roles",
		Installs:         true,
	}
	if err := RecordProject(cacheDir, run); err != nil {
		t.Fatalf("RecordProject: %v", err)
	}
	record := mustLoadProjectRecord(t, cacheDir, projectDir)
	if want := filepath.Join(projectDir, "requirements.yml"); record.RequirementsFile != want {
		t.Fatalf("RequirementsFile = %q, want %q", record.RequirementsFile, want)
	}
	if want := filepath.Join(parent, ".collections"); record.CollectionsPath != want {
		t.Fatalf("CollectionsPath = %q, want %q", record.CollectionsPath, want)
	}
	if want := filepath.Join(parent, ".roles"); record.RolesPath != want {
		t.Fatalf("RolesPath = %q, want %q", record.RolesPath, want)
	}
}

// TestRecordLeavesAPathAbsCannotResolveUnrecorded pins that a relative path is
// recorded as "" once the working directory is gone, so cleanup scans nothing
// rather than a guess. Not parallel: t.Chdir; skipped where Abs still answers.
func TestRecordLeavesAPathAbsCannotResolveUnrecorded(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone")
	if err := os.Mkdir(gone, helpers.DirMod); err != nil {
		t.Fatalf("mkdir %s: %v", gone, err)
	}
	projectDir := t.TempDir()
	t.Chdir(gone)
	if err := os.Remove(gone); err != nil {
		t.Fatalf("remove %s: %v", gone, err)
	}
	if abs, err := helpers.PhysicalAbs(".collections"); err == nil {
		t.Skipf("this platform still resolves a removed working directory, as %q", abs)
	}

	registry := &ProjectRegistry{}
	registry.Record(ProjectRun{
		RequirementsFile: filepath.Join(projectDir, "requirements.yml"),
		CollectionsPath:  ".collections",
		RolesPath:        filepath.Join(projectDir, ".roles"),
		Installs:         true,
	})
	record := registry.Projects[projectDir]
	if record.CollectionsPath != "" {
		t.Fatalf("CollectionsPath = %q, want \"\" when Abs fails", record.CollectionsPath)
	}
	if want := filepath.Join(projectDir, ".roles"); record.RolesPath != want {
		t.Fatalf("RolesPath = %q, want the absolute %q kept", record.RolesPath, want)
	}
}

// physicalTempDir is a fresh t.TempDir with its symlinks resolved, the spelling
// the kernel gives the working directory; t.TempDir sits under a symlink on macOS.
func physicalTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	return dir
}

// TestRecordProjectResolvesPathsFromASymlinkedWorkingDirectory enters real/x by
// the link repo/deploy: "../" names real, where the kernel opens the file and
// the trees, not repo, where $PWD points. Not parallel: t.Chdir.
func TestRecordProjectResolvesPathsFromASymlinkedWorkingDirectory(t *testing.T) {
	root := physicalTempDir(t)
	target := filepath.Join(root, "real", "x")
	link := filepath.Join(root, "repo", "deploy")
	for _, dir := range []string{target, filepath.Dir(link)} {
		if err := os.MkdirAll(dir, helpers.DirMod); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("symlink %s: %v", link, err)
	}
	cacheDir := t.TempDir()
	t.Chdir(link)

	run := ProjectRun{
		RequirementsFile: filepath.Join("..", "requirements.yml"),
		CollectionsPath:  filepath.Join("..", "coll"),
		RolesPath:        filepath.Join("..", "roles"),
		Installs:         true,
	}
	if err := RecordProject(cacheDir, run); err != nil {
		t.Fatalf("RecordProject: %v", err)
	}
	physical := filepath.Join(root, "real")
	record := mustLoadProjectRecord(t, cacheDir, physical)
	for field, pair := range map[string][2]string{
		"RequirementsFile": {record.RequirementsFile, filepath.Join(physical, "requirements.yml")},
		"CollectionsPath":  {record.CollectionsPath, filepath.Join(physical, "coll")},
		"RolesPath":        {record.RolesPath, filepath.Join(physical, "roles")},
	} {
		if pair[0] != pair[1] {
			t.Errorf("%s = %q, want %q under the link's target, not its parent", field, pair[0], pair[1])
		}
	}
}

// TestRecordProjectWithoutACacheDirWritesNothing pins that an empty cache dir
// is a no-op, not a registry in the working directory. Not parallel: t.Chdir.
func TestRecordProjectWithoutACacheDirWritesNothing(t *testing.T) {
	work := t.TempDir()
	t.Chdir(work)
	run := ProjectRun{RequirementsFile: filepath.Join(work, "requirements.yml"), CollectionsPath: "collections", Installs: true}
	if err := RecordProject("", run); err != nil {
		t.Fatalf("RecordProject(\"\") = %v, want nil", err)
	}
	entries, err := os.ReadDir(work)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("RecordProject(\"\") wrote %v into the working directory, want nothing", entries)
	}
}

// TestRecordProjectLeavesACorruptRegistryAlone pins that a registry that does
// not decode fails the record and is never overwritten, so cleanup still
// refuses to treat its projects as gone.
func TestRecordProjectLeavesACorruptRegistryAlone(t *testing.T) {
	t.Parallel()
	cacheDir := t.TempDir()
	corrupt := []byte("{not json")
	writeRegistryFile(t, cacheDir, corrupt)

	run := ProjectRun{RequirementsFile: filepath.Join(t.TempDir(), "requirements.yml")}
	if err := RecordProject(cacheDir, run); !errors.Is(err, helpers.ErrCorruptProjectRegistry) {
		t.Fatalf("RecordProject = %v, want ErrCorruptProjectRegistry", err)
	}
	//nolint:gosec // G304: the path is under this test's own t.TempDir.
	got, err := os.ReadFile(filepath.Join(cacheDir, helpers.StoreDBProjects))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !bytes.Equal(got, corrupt) {
		t.Fatalf("registry = %q after a refused record, want %q untouched", got, corrupt)
	}
}

// TestLoadProjectRegistryReportsARegistryItCannotRead pins that a read failure
// other than absence is an error, never an empty registry cleanup would trust.
func TestLoadProjectRegistryReportsARegistryItCannotRead(t *testing.T) {
	t.Parallel()
	cacheDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(cacheDir, helpers.StoreDBProjects), helpers.DirMod); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	registry, err := LoadProjectRegistry(cacheDir)
	if err == nil || errors.Is(err, os.ErrNotExist) {
		t.Fatalf("LoadProjectRegistry = %v, want a read error other than absence", err)
	}
	if registry != nil {
		t.Fatalf("LoadProjectRegistry registry = %#v, want nil", registry)
	}
}

// TestSaveProjectRegistrySkipsANilRegistry pins that nil writes no file.
func TestSaveProjectRegistrySkipsANilRegistry(t *testing.T) {
	t.Parallel()
	cacheDir := t.TempDir()
	if err := saveProjectRegistry(cacheDir, nil); err != nil {
		t.Fatalf("saveProjectRegistry(nil) = %v, want nil", err)
	}
	if _, err := os.Stat(filepath.Join(cacheDir, helpers.StoreDBProjects)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Stat(registry) = %v, want no file written", err)
	}
}

// TestSaveProjectRegistryReportsWhereItCannotWrite pins that a cache dir that
// cannot be created, or cannot take a temp file, fails the save and leaves
// any registry already there as it was.
func TestSaveProjectRegistryReportsWhereItCannotWrite(t *testing.T) {
	t.Parallel()
	registry := &ProjectRegistry{Projects: map[string]ProjectRecord{"/p": {RequirementsFile: "/p/requirements.yml"}}}

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "blocker"), nil, helpers.FileMod); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := saveProjectRegistry(filepath.Join(root, "blocker", "cache"), registry); err == nil {
		t.Error("saveProjectRegistry under a regular file = nil, want an error")
	}

	locked := t.TempDir()
	writeRegistryFile(t, locked, []byte(`{"projects":{}}`))
	//nolint:gosec // G302: 0o555 is a directory mode (read and traverse, no write), the condition under test.
	if err := os.Chmod(locked, 0o555); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	//nolint:gosec // G302: helpers.DirMod is a directory mode.
	t.Cleanup(func() { _ = os.Chmod(locked, helpers.DirMod) })
	if err := os.WriteFile(filepath.Join(locked, "probe"), nil, helpers.FileMod); err == nil {
		t.Skip("this process can write to a 0o555 directory (running as root?)")
	}
	if err := saveProjectRegistry(locked, registry); !errors.Is(err, os.ErrPermission) {
		t.Errorf("saveProjectRegistry in a read-only dir = %v, want os.ErrPermission", err)
	}
	loaded, err := LoadProjectRegistry(locked)
	if err != nil || len(loaded.Projects) != 0 {
		t.Errorf("registry after a refused save = %#v, %v; want the empty one left in place", loaded, err)
	}
}
