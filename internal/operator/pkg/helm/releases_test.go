package helm

import (
	"encoding/base64"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"

	"github.com/agentkube/operator/pkg/cache"
	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/cli"
	kubefake "helm.sh/helm/v3/pkg/kube/fake"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/storage"
	"helm.sh/helm/v3/pkg/storage/driver"
)

// newReleases is a handler that keeps its releases in memory and accepts
// whatever it is asked to install.
func newReleases(t *testing.T) *Handler {
	t.Helper()

	return &Handler{
		Configuration: &action.Configuration{
			Releases:     storage.Init(driver.NewMemory()),
			KubeClient:   &kubefake.PrintingKubeClient{Out: io.Discard},
			Capabilities: chartutil.DefaultCapabilities,
			Log:          func(string, ...any) {},
		},
		EnvSettings: &cli.EnvSettings{},
		Cache:       cache.New[interface{}](),
	}
}

// writeChart puts a chart with one setting, colour, in a temporary folder.
func writeChart(t *testing.T, kind string) string {
	t.Helper()

	folder := filepath.Join(t.TempDir(), "web")
	if err := os.MkdirAll(filepath.Join(folder, "templates"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"Chart.yaml":  "apiVersion: v2\nname: web\nversion: 1.2.0\ntype: " + kind + "\n",
		"values.yaml": "colour: blue\n",
		"templates/settings.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: {{ .Release.Name }}\n" +
			"data:\n  colour: {{ .Values.colour }}\n",
	} {
		if err := os.WriteFile(filepath.Join(folder, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return folder
}

func request(name, chart, values string) CommonInstallUpdateRequest {
	return CommonInstallUpdateRequest{
		Name: name, Namespace: "shop", Description: "for the shop", Chart: chart, Version: "1.2.0",
		Values: base64.StdEncoding.EncodeToString([]byte(values)),
	}
}

func expectOutcome(t *testing.T, h *Handler, action, name, want string) {
	t.Helper()

	status, err := h.GetReleaseStatus(action, name)
	if err != nil {
		t.Fatalf("GetReleaseStatus: %v", err)
	}
	if status.Status != want {
		t.Fatalf("%s is %q, want %q", action, status.Status, want)
	}
	if (status.Err != nil) != (want == Failed) {
		t.Errorf("%s is %s and the reason is %v", action, want, status.Err)
	}
}

// colour is the setting used by the version of the release that is in use.
func colour(t *testing.T, h *Handler, name string) any {
	t.Helper()

	current, err := h.Releases.Deployed(name)
	if err != nil {
		t.Fatalf("no release called %s is in use: %v", name, err)
	}

	return current.Config["colour"]
}

func TestReleaseCanBeInstalledUpgradedRolledBackAndRemoved(t *testing.T) {
	h, chart := newReleases(t), writeChart(t, "application")

	h.InstallRelease(InstallRequest{CommonInstallUpdateRequest: request("web", chart, "colour: red")})
	expectOutcome(t, h, "install", "web", Success)
	if got := colour(t, h, "web"); got != "red" {
		t.Errorf("colour after installing = %v, want red", got)
	}

	h.UpgradeRelease(UpgradeReleaseRequest{CommonInstallUpdateRequest: request("web", chart, "colour: green")})
	expectOutcome(t, h, "upgrade", "web", Success)
	if got := colour(t, h, "web"); got != "green" {
		t.Errorf("colour after upgrading = %v, want green", got)
	}

	h.RollbackRelease(RollbackReleaseRequest{Name: "web", Namespace: "shop", Revision: 1})
	expectOutcome(t, h, "rollback", "web", Success)
	if got := colour(t, h, "web"); got != "red" {
		t.Errorf("colour after rolling back = %v, want red", got)
	}

	h.UninstallRelease(UninstallReleaseRequest{Name: "web", Namespace: "shop"})
	expectOutcome(t, h, "uninstall", "web", Success)
	if _, err := h.Releases.Deployed("web"); err == nil {
		t.Error("the release is still in use after it was removed")
	}
}

func TestInstallThatCannotWorkSaysWhy(t *testing.T) {
	chart := writeChart(t, "application")
	badValues := request("web", chart, "")
	badValues.Values = "not base64!"

	for name, req := range map[string]CommonInstallUpdateRequest{
		"no such chart":              request("web", filepath.Join(t.TempDir(), "missing"), ""),
		"a chart for other charts":   request("web", writeChart(t, "library"), ""),
		"values that are not YAML":   request("web", chart, "colour: [red"),
		"values that are not base64": badValues,
	} {
		t.Run(name, func(t *testing.T) {
			h := newReleases(t)
			h.InstallRelease(InstallRequest{CommonInstallUpdateRequest: req})
			expectOutcome(t, h, "install", "web", Failed)
			if releases, _ := h.Releases.ListReleases(); len(releases) != 0 {
				t.Errorf("%d releases were recorded, want none", len(releases))
			}
		})
	}
}

func TestInstallingTheSameNameTwiceKeepsTheFirst(t *testing.T) {
	h, chart := newReleases(t), writeChart(t, "application")

	h.InstallRelease(InstallRequest{CommonInstallUpdateRequest: request("web", chart, "colour: red")})
	h.InstallRelease(InstallRequest{CommonInstallUpdateRequest: request("web", chart, "colour: green")})

	expectOutcome(t, h, "install", "web", Failed)
	if got := colour(t, h, "web"); got != "red" {
		t.Errorf("colour = %v, want the first release unchanged", got)
	}
}

func TestChangingAReleaseThatIsNotThereFails(t *testing.T) {
	h := newReleases(t)

	h.UpgradeRelease(UpgradeReleaseRequest{CommonInstallUpdateRequest: request("gone", writeChart(t, "application"), "")})
	h.RollbackRelease(RollbackReleaseRequest{Name: "gone", Namespace: "shop", Revision: 1})
	h.UninstallRelease(UninstallReleaseRequest{Name: "gone", Namespace: "shop"})

	for _, action := range []string{"upgrade", "rollback", "uninstall"} {
		expectOutcome(t, h, action, "gone", Failed)
	}
}

func TestReleasesCanBeFiltered(t *testing.T) {
	h := newReleases(t)
	for name, status := range map[string]release.Status{
		"web": release.StatusDeployed, "web-admin": release.StatusFailed,
		"database": release.StatusDeployed, "old": release.StatusUninstalled,
	} {
		item := release.Mock(&release.MockReleaseOptions{Name: name, Namespace: "shop", Status: status})
		if err := h.Releases.Create(item); err != nil {
			t.Fatal(err)
		}
	}
	yes, two, filter := true, 2, "^web"

	tests := map[string]struct {
		req  ListReleaseRequest
		want []string
	}{
		"as usual, leaving out removed ones": {ListReleaseRequest{}, []string{"database", "web", "web-admin"}},
		"every one":                          {ListReleaseRequest{All: &yes}, []string{"database", "old", "web", "web-admin"}},
		"failed":                             {ListReleaseRequest{Failed: &yes}, []string{"web-admin"}},
		"removed":                            {ListReleaseRequest{Uninstalled: &yes}, []string{"old"}},
		"by name":                            {ListReleaseRequest{Filter: &filter}, []string{"web", "web-admin"}},
		"the first two":                      {ListReleaseRequest{Limit: &two}, []string{"database", "web"}},
		"after the first two":                {ListReleaseRequest{Offset: &two}, []string{"web-admin"}},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			releases, err := GetReleases(test.req, h.Configuration)
			if err != nil {
				t.Fatalf("GetReleases: %v", err)
			}
			got := []string{}
			for _, item := range releases {
				got = append(got, item.Name)
			}
			sort.Strings(got)
			if !reflect.DeepEqual(got, test.want) {
				t.Errorf("releases = %v, want %v", got, test.want)
			}
		})
	}
}

func TestProgressIsKeptForEachActionAndRelease(t *testing.T) {
	h := newReleases(t)
	if err := h.SetReleaseStatus("install", "web", Processing, nil); err != nil {
		t.Fatal(err)
	}
	if err := h.SetReleaseStatus("upgrade", "web", Failed, errors.New("no room")); err != nil {
		t.Fatal(err)
	}

	expectOutcome(t, h, "install", "web", Processing)
	expectOutcome(t, h, "upgrade", "web", Failed)
	if _, err := h.GetReleaseStatus("install", "database"); err == nil {
		t.Error("a release nobody has touched has a status")
	}
}

func TestIncompleteRequestsAreRefused(t *testing.T) {
	complete := request("web", "shop/web", "")
	noChart, noNamespace := complete, complete
	noChart.Chart, noNamespace.Namespace = "", ""

	type checked interface{ Validate() error }
	tests := map[string]struct {
		req  checked
		want bool
	}{
		"install":                      {&InstallRequest{CommonInstallUpdateRequest: complete}, true},
		"install with no chart":        {&InstallRequest{CommonInstallUpdateRequest: noChart}, false},
		"upgrade":                      {&UpgradeReleaseRequest{CommonInstallUpdateRequest: complete}, true},
		"upgrade with no namespace":    {&UpgradeReleaseRequest{CommonInstallUpdateRequest: noNamespace}, false},
		"rollback":                     {&RollbackReleaseRequest{Name: "web", Namespace: "shop", Revision: 2}, true},
		"rollback to nowhere":          {&RollbackReleaseRequest{Name: "web", Namespace: "shop"}, false},
		"status":                       {&ActionStatusRequest{Name: "web", Action: "rollback"}, true},
		"status of an unknown action":  {&ActionStatusRequest{Name: "web", Action: "explode"}, false},
		"status of an unnamed release": {&ActionStatusRequest{Action: "install"}, false},
	}
	for name, test := range tests {
		if err := test.req.Validate(); (err == nil) != test.want {
			t.Errorf("%s: accepted = %v, want %v (%v)", name, err == nil, test.want, err)
		}
	}
}
