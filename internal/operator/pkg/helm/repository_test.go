package helm

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"testing"

	"helm.sh/helm/v3/pkg/cli"
)

const shopIndex = `apiVersion: v1
entries:
  web:
  - {name: web, version: 1.2.0, appVersion: "7.1", description: A web server}
  - {name: web, version: 1.3.0, appVersion: "7.2", description: A web server}
  database:
  - {name: database, version: 0.4.0, appVersion: "15", description: Keeps data}
`

func repositorySettings(t *testing.T) *cli.EnvSettings {
	t.Helper()

	// Helm downloads to its own cache folder, whatever the settings say, so
	// both have to point away from the one on this computer.
	folder := t.TempDir()
	t.Setenv("HELM_CACHE_HOME", folder)

	return &cli.EnvSettings{
		RepositoryConfig: filepath.Join(folder, "config", "repositories.yaml"),
		RepositoryCache:  filepath.Join(folder, "repository"),
	}
}

// chartServer is a repository that has two charts.
func chartServer(t *testing.T) string {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/charts/index.yaml" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(shopIndex))
	}))
	t.Cleanup(server.Close)

	return server.URL + "/charts"
}

func expectRepositories(t *testing.T, settings *cli.EnvSettings, want ...RepositoryInfo) {
	t.Helper()

	got, err := ListRepositories(settings)
	if err != nil {
		t.Fatalf("ListRepositories: %v", err)
	}
	if len(got) != len(want) || (len(want) > 0 && !reflect.DeepEqual(got, want)) {
		t.Errorf("repositories = %v, want %v", got, want)
	}
}

func TestSomeoneWhoHasNeverUsedHelmHasNoRepositories(t *testing.T) {
	expectRepositories(t, repositorySettings(t))
}

func TestRepositoryCanBeAddedChangedAndRemoved(t *testing.T) {
	settings, url := repositorySettings(t), chartServer(t)

	for _, name := range []string{"shop", "other"} {
		if err := AddRepository(name, url, settings); err != nil {
			t.Fatalf("AddRepository: %v", err)
		}
	}
	expectRepositories(t, settings, RepositoryInfo{"shop", url}, RepositoryInfo{"other", url})

	if err := UpdateRepository("shop", "https://charts.example.com", settings); err != nil {
		t.Fatalf("UpdateRepository: %v", err)
	}
	expectRepositories(t, settings, RepositoryInfo{"shop", "https://charts.example.com"}, RepositoryInfo{"other", url})

	if err := RemoveRepository("shop", settings); err != nil {
		t.Fatalf("RemoveRepository: %v", err)
	}
	expectRepositories(t, settings, RepositoryInfo{"other", url})
}

func TestAddingTheSameRepositoryTwiceKeepsOne(t *testing.T) {
	settings, url := repositorySettings(t), chartServer(t)

	for range 2 {
		if err := AddRepository("shop", url, settings); err != nil {
			t.Fatalf("AddRepository: %v", err)
		}
	}
	expectRepositories(t, settings, RepositoryInfo{"shop", url})
}

func TestRepositoryThatCannotBeReadIsNotAdded(t *testing.T) {
	settings, url := repositorySettings(t), chartServer(t)

	if err := AddRepository("shop", url+"/wrong", settings); err == nil {
		t.Error("an address with no charts was accepted")
	}
	expectRepositories(t, settings)
}

func TestChartsFromARepositoryCanBeSearched(t *testing.T) {
	settings := repositorySettings(t)
	if err := AddRepository("shop", chartServer(t), settings); err != nil {
		t.Fatalf("AddRepository: %v", err)
	}

	tests := map[string]int{"": 3, "web": 2, "WEB": 2, "data": 1, "missing": 0}
	for filter, want := range tests {
		charts, err := ListCharts(filter, settings)
		if err != nil {
			t.Fatalf("ListCharts: %v", err)
		}
		if len(charts) != want {
			t.Errorf("%q found %v, want %d charts", filter, charts, want)
		}
	}

	charts, err := ListCharts("database", settings)
	if err != nil {
		t.Fatalf("ListCharts: %v", err)
	}
	want := ChartInfo{Name: "shop/database", Description: "Keeps data", Version: "0.4.0", AppVersion: "15", Repository: "shop"}
	if len(charts) != 1 || charts[0] != want {
		t.Errorf("charts = %+v, want %+v", charts, want)
	}
}
