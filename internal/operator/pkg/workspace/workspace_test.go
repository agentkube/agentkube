package workspace

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// newManager returns a manager whose file lives in a folder of its own, so a
// test never touches the workspaces of the person running it.
func newManager(t *testing.T) *WorkspaceManager {
	t.Helper()
	t.Setenv("CONFIG", t.TempDir())

	manager := NewWorkspaceManager()
	if err := manager.InitializeFile(); err != nil {
		t.Fatalf("InitializeFile: %v", err)
	}

	return manager
}

func mustCreate(t *testing.T, manager *WorkspaceManager, workspaces ...Workspace) {
	t.Helper()

	for _, workspace := range workspaces {
		if err := manager.CreateWorkspace(workspace); err != nil {
			t.Fatalf("CreateWorkspace(%q): %v", workspace.Name, err)
		}
	}
}

func names(t *testing.T, manager *WorkspaceManager) []string {
	t.Helper()

	workspaces, err := manager.ListWorkspaces()
	if err != nil {
		t.Fatalf("ListWorkspaces: %v", err)
	}

	result := []string{}
	for _, workspace := range workspaces {
		result = append(result, workspace.Name)
	}

	return result
}

func expectNames(t *testing.T, manager *WorkspaceManager, want ...string) {
	t.Helper()

	if got := names(t, manager); !reflect.DeepEqual(got, append([]string{}, want...)) {
		t.Errorf("workspaces = %v, want %v", got, want)
	}
}

func TestCreatedWorkspaceSurvivesARestart(t *testing.T) {
	manager := newManager(t)
	want := Workspace{
		Name:        "payments",
		Description: "Checkout and billing",
		Clusters: []ClusterInfo{
			{Name: "prod", Context: "prod-admin", Server: "https://prod.example.test"},
		},
	}
	mustCreate(t, manager, want)

	got, err := NewWorkspaceManager().GetWorkspace("payments")
	if err != nil {
		t.Fatalf("GetWorkspace: %v", err)
	}
	if !reflect.DeepEqual(*got, want) {
		t.Errorf("workspace after restart = %+v, want %+v", *got, want)
	}
}

func TestInitializeFileKeepsExistingWorkspaces(t *testing.T) {
	manager := newManager(t)
	mustCreate(t, manager, Workspace{Name: "payments"})

	if err := manager.InitializeFile(); err != nil {
		t.Fatalf("InitializeFile: %v", err)
	}

	expectNames(t, manager, "payments")
}

func TestCreateWorkspaceRefusesBadNames(t *testing.T) {
	manager := newManager(t)

	for _, name := range []string{"", "two words", "a/b", "café", "dot.name", "line\nbreak"} {
		if err := manager.CreateWorkspace(Workspace{Name: name}); err == nil {
			t.Errorf("CreateWorkspace(%q) was accepted", name)
		}
	}

	expectNames(t, manager)
}

func TestCreateWorkspaceRefusesADuplicateAndKeepsTheFirst(t *testing.T) {
	manager := newManager(t)
	mustCreate(t, manager, Workspace{Name: "payments", Description: "first"})

	if err := manager.CreateWorkspace(Workspace{Name: "payments", Description: "second"}); err == nil {
		t.Fatal("a second workspace with the same name was accepted")
	}

	got, err := manager.GetWorkspace("payments")
	if err != nil {
		t.Fatalf("GetWorkspace: %v", err)
	}
	if got.Description != "first" {
		t.Errorf("description = %q, want the first one to be kept", got.Description)
	}
	expectNames(t, manager, "payments")
}

func TestRenameKeepsClustersAndOtherWorkspaces(t *testing.T) {
	manager := newManager(t)
	clusters := []ClusterInfo{{Name: "prod"}, {Name: "staging"}}
	mustCreate(t, manager,
		Workspace{Name: "before"},
		Workspace{Name: "payments", Clusters: clusters},
		Workspace{Name: "after"},
	)

	if err := manager.UpdateWorkspace("payments", Workspace{Name: "billing", Clusters: clusters}); err != nil {
		t.Fatalf("UpdateWorkspace: %v", err)
	}

	expectNames(t, manager, "before", "billing", "after")

	got, err := manager.GetWorkspace("billing")
	if err != nil {
		t.Fatalf("GetWorkspace: %v", err)
	}
	if !reflect.DeepEqual(got.Clusters, clusters) {
		t.Errorf("clusters = %v, want %v", got.Clusters, clusters)
	}
}

func TestRenameIsRefusedWhenItWouldLoseAWorkspace(t *testing.T) {
	tests := map[string]struct {
		from, to string
	}{
		"name already taken":  {"payments", "search"},
		"name not allowed":    {"payments", "two words"},
		"no such workspace":   {"missing", "billing"},
		"empty name supplied": {"payments", ""},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			manager := newManager(t)
			mustCreate(t, manager, Workspace{Name: "payments"}, Workspace{Name: "search"})

			if err := manager.UpdateWorkspace(test.from, Workspace{Name: test.to}); err == nil {
				t.Errorf("rename from %q to %q was accepted", test.from, test.to)
			}

			expectNames(t, manager, "payments", "search")
		})
	}
}

func TestDeleteWorkspaceRemovesOnlyTheOneNamed(t *testing.T) {
	manager := newManager(t)
	mustCreate(t, manager, Workspace{Name: "one"}, Workspace{Name: "two"}, Workspace{Name: "three"})

	if err := manager.DeleteWorkspace("two"); err != nil {
		t.Fatalf("DeleteWorkspace: %v", err)
	}
	expectNames(t, manager, "one", "three")

	if err := manager.DeleteWorkspace("two"); err == nil {
		t.Error("deleting a workspace that is not there reported success")
	}
	expectNames(t, manager, "one", "three")
}

func TestClustersCanBeAddedAndRemoved(t *testing.T) {
	manager := newManager(t)
	mustCreate(t, manager, Workspace{Name: "payments"}, Workspace{Name: "search"})

	for _, name := range []string{"prod", "staging", "dev"} {
		if err := manager.AddClusterToWorkspace("payments", ClusterInfo{Name: name}); err != nil {
			t.Fatalf("AddClusterToWorkspace(%q): %v", name, err)
		}
	}
	if err := manager.AddClusterToWorkspace("payments", ClusterInfo{Name: "prod"}); err == nil {
		t.Error("the same cluster was added twice")
	}
	if err := manager.RemoveClusterFromWorkspace("payments", "staging"); err != nil {
		t.Fatalf("RemoveClusterFromWorkspace: %v", err)
	}
	if err := manager.RemoveClusterFromWorkspace("payments", "staging"); err == nil {
		t.Error("removing a cluster that is not there reported success")
	}

	got, err := manager.GetWorkspace("payments")
	if err != nil {
		t.Fatalf("GetWorkspace: %v", err)
	}
	if want := []ClusterInfo{{Name: "prod"}, {Name: "dev"}}; !reflect.DeepEqual(got.Clusters, want) {
		t.Errorf("clusters = %v, want %v", got.Clusters, want)
	}

	other, err := manager.GetWorkspace("search")
	if err != nil {
		t.Fatalf("GetWorkspace: %v", err)
	}
	if len(other.Clusters) != 0 {
		t.Errorf("the other workspace gained clusters: %v", other.Clusters)
	}
}

func TestClusterChangesNeedAnExistingWorkspace(t *testing.T) {
	manager := newManager(t)

	if err := manager.AddClusterToWorkspace("missing", ClusterInfo{Name: "prod"}); err == nil {
		t.Error("a cluster was added to a workspace that is not there")
	}
	if err := manager.RemoveClusterFromWorkspace("missing", "prod"); err == nil {
		t.Error("a cluster was removed from a workspace that is not there")
	}
}

func TestEmptyFileReadsAsNoWorkspaces(t *testing.T) {
	manager := newManager(t)
	if err := os.WriteFile(GetWorkspaceFilePath(), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	expectNames(t, manager)
	mustCreate(t, manager, Workspace{Name: "payments"})
	expectNames(t, manager, "payments")
}

func TestDamagedFileIsReportedAndLeftAlone(t *testing.T) {
	manager := newManager(t)
	damaged := []byte(`{"workspaces": [{"name": "payments"`)
	if err := os.WriteFile(GetWorkspaceFilePath(), damaged, 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := manager.ListWorkspaces(); err == nil {
		t.Error("a damaged file was read without an error")
	}
	if err := manager.CreateWorkspace(Workspace{Name: "search"}); err == nil {
		t.Error("a workspace was created on top of a damaged file")
	}

	got, err := os.ReadFile(GetWorkspaceFilePath())
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(damaged) {
		t.Errorf("the damaged file was changed to %q", got)
	}
}

func TestWorkspaceFileGoesInTheAppFolderByDefault(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CONFIG", "")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	if got, want := GetWorkspaceFilePath(), filepath.Join(home, ".agentkube", "workspace.json"); got != want {
		t.Errorf("GetWorkspaceFilePath() = %q, want %q", got, want)
	}
	if err := NewWorkspaceManager().InitializeFile(); err != nil {
		t.Errorf("the first run could not create the file: %v", err)
	}
}
