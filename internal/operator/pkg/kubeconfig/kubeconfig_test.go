package kubeconfig

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"k8s.io/client-go/tools/clientcmd/api"
)

// twoClusters has the shape of a file that people really have: two clusters,
// one user of their own for each, and a namespace set on one context.
const twoClusters = `
apiVersion: v1
kind: Config
current-context: staging
clusters:
- name: prod-cluster
  cluster:
    server: https://prod.example.test:6443
- name: staging-cluster
  cluster:
    server: https://staging.example.test
users:
- name: prod-user
  user:
    username: prod
    password: example
- name: staging-user
  user:
    username: staging
    password: example
contexts:
- name: prod
  context:
    cluster: prod-cluster
    user: prod-user
    namespace: payments
- name: staging
  context:
    cluster: staging-cluster
    user: staging-user
`

// oneCluster returns a kubeconfig with a single context of the given name.
func oneCluster(name string) string {
	return `
apiVersion: v1
kind: Config
clusters:
- name: ` + name + `-cluster
  cluster:
    server: https://` + name + `.example.test
users:
- name: ` + name + `-user
  user:
    username: ` + name + `
contexts:
- name: ` + name + `
  context:
    cluster: ` + name + `-cluster
    user: ` + name + `-user
`
}

func writeFile(t *testing.T, name, content string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}

func contextNames(contexts []Context) []string {
	names := []string{}
	for _, context := range contexts {
		names = append(names, context.Name)
	}
	sort.Strings(names)

	return names
}

func expectContexts(t *testing.T, contexts []Context, want ...string) {
	t.Helper()

	if got := contextNames(contexts); !reflect.DeepEqual(got, append([]string{}, want...)) {
		t.Errorf("contexts = %v, want %v", got, want)
	}
}

// load reads a kubeconfig that is expected to be readable as a whole.
func load(t *testing.T, content string) ([]Context, []ContextLoadError) {
	t.Helper()

	contexts, problems, err := LoadContextsFromData([]byte(content), DynamicCluster, true)
	if err != nil {
		t.Fatalf("LoadContextsFromData: %v", err)
	}

	return contexts, problems
}

func TestEachContextGetsItsOwnClusterAndUser(t *testing.T) {
	contexts, problems, err := LoadContextsFromFile(writeFile(t, "config", twoClusters), KubeConfig)
	if err != nil || len(problems) != 0 {
		t.Fatalf("LoadContextsFromFile: %v, %v", problems, err)
	}
	expectContexts(t, contexts, "prod", "staging")

	want := map[string]struct{ server, user, namespace string }{
		"prod":    {"https://prod.example.test:6443", "prod", "payments"},
		"staging": {"https://staging.example.test", "staging", ""},
	}
	for _, context := range contexts {
		expected := want[context.Name]
		if context.Cluster.Server != expected.server {
			t.Errorf("%s: server = %q, want %q", context.Name, context.Cluster.Server, expected.server)
		}
		if context.AuthInfo.Username != expected.user {
			t.Errorf("%s: user = %q, want %q", context.Name, context.AuthInfo.Username, expected.user)
		}
		if context.KubeContext.Namespace != expected.namespace {
			t.Errorf("%s: namespace = %q, want %q", context.Name, context.KubeContext.Namespace, expected.namespace)
		}
		if context.SourceStr() != "kubeconfig" {
			t.Errorf("%s: source = %q, want kubeconfig", context.Name, context.SourceStr())
		}
	}
}

func TestLoadedContextCanBeUsedToConnect(t *testing.T) {
	contexts, _ := load(t, twoClusters)

	for _, context := range contexts {
		config, err := context.RESTConfig()
		if err != nil {
			t.Fatalf("%s: RESTConfig: %v", context.Name, err)
		}
		if config.Host != context.Cluster.Server {
			t.Errorf("%s: host = %q, want %q", context.Name, config.Host, context.Cluster.Server)
		}
		if config.Username != context.Name {
			t.Errorf("%s: username = %q, want its own user", context.Name, config.Username)
		}
	}

	if _, err := (&Context{}).RESTConfig(); err == nil {
		t.Error("an empty context gave connection details")
	}
}

func TestPrivateKeyAndCertificateAreRead(t *testing.T) {
	encode := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	content := strings.Replace(oneCluster("prod"), "    username: prod\n",
		"    client-certificate-data: "+encode("cert")+"\n    client-key-data: "+encode("key")+"\n", 1)

	contexts, problems := load(t, content)
	if len(contexts) != 1 || len(problems) != 0 {
		t.Fatalf("contexts = %v, problems = %v", contexts, problems)
	}

	user := contexts[0].AuthInfo
	if string(user.ClientCertificateData) != "cert" || string(user.ClientKeyData) != "key" {
		t.Errorf("certificate = %q, key = %q", user.ClientCertificateData, user.ClientKeyData)
	}
}

func TestContextNamesAreMadeSafeForURLs(t *testing.T) {
	content := strings.NewReplacer(
		"- name: prod\n", "- name: arn:aws:eks:eu-west-1:000000000000:cluster/prod\n",
		"- name: staging\n", "- name: my staging\n",
	).Replace(twoClusters)

	contexts, problems := load(t, content)
	if len(problems) != 0 {
		t.Fatalf("problems = %v", problems)
	}
	expectContexts(t, contexts, "arn:aws:eks:eu-west-1:000000000000:cluster--prod", "my__staging")

	for _, context := range contexts {
		if _, err := context.RESTConfig(); err != nil {
			t.Errorf("%s: RESTConfig: %v", context.Name, err)
		}
	}
}

func TestOneBadContextDoesNotHideTheGoodOnes(t *testing.T) {
	tests := map[string]struct {
		old, new string
		mentions string
	}{
		"missing user":      {"    user: prod-user\n", "    user: nobody\n", "nobody"},
		"missing cluster":   {"    cluster: prod-cluster\n", "    cluster: nowhere\n", "nowhere"},
		"broken key":        {"    username: prod\n", "    client-key-data: '***'\n", "client-key-data"},
		"broken authority":  {"https://prod.example.test:6443\n", "https://prod.example.test\n    certificate-authority-data: '***'\n", "certificate-authority-data"},
		"context is a word": {"- name: prod\n  context:\n    cluster: prod-cluster\n    user: prod-user\n    namespace: payments\n", "- name: prod\n  context: nonsense\n", "prod"},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			content := strings.Replace(twoClusters, test.old, test.new, 1)
			if content == twoClusters {
				t.Fatal("the sample file was not changed")
			}

			contexts, problems := load(t, content)
			expectContexts(t, contexts, "staging")
			if len(problems) != 1 {
				t.Fatalf("problems = %v, want one", problems)
			}
			if got := problems[0].Error.Error(); !strings.Contains(got, test.mentions) {
				t.Errorf("message = %q, want it to mention %q", got, test.mentions)
			}
		})
	}
}

func TestFilesThatAreNotAKubeconfigAreRefused(t *testing.T) {
	for name, content := range map[string]string{
		"empty":       "",
		"not YAML":    "contexts: [",
		"no contexts": "apiVersion: v1\nkind: Config\n",
		"other YAML":  "apiVersion: v1\nkind: Pod\nmetadata:\n  name: web\n",
	} {
		if _, _, err := LoadContextsFromData([]byte(content), KubeConfig, true); err == nil {
			t.Errorf("%s: loaded without an error", name)
		}
	}

	if _, _, err := LoadContextsFromFile(filepath.Join(t.TempDir(), "missing"), KubeConfig); err == nil {
		t.Error("a missing file loaded without an error")
	}
}

func TestLoadContextsFromBase64String(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString([]byte(twoClusters))

	contexts, problems, err := LoadContextsFromBase64String(encoded, DynamicCluster)
	if err != nil || len(problems) != 0 {
		t.Fatalf("LoadContextsFromBase64String: %v, %v", problems, err)
	}
	expectContexts(t, contexts, "prod", "staging")

	if _, _, err := LoadContextsFromBase64String("not base64!", DynamicCluster); err == nil {
		t.Error("text that is not base64 loaded without an error")
	}
}

func TestSeveralFilesAreReadAsAKubeconfigPath(t *testing.T) {
	paths := strings.Join([]string{
		writeFile(t, "config", twoClusters),
		writeFile(t, "extra", oneCluster("dev")),
	}, string(os.PathListSeparator))

	contexts, problems, err := LoadContextsFromMultipleFiles(paths, KubeConfig)
	if err != nil || len(problems) != 0 {
		t.Fatalf("LoadContextsFromMultipleFiles: %v, %v", problems, err)
	}
	expectContexts(t, contexts, "dev", "prod", "staging")
}

func TestLoadContextsFromAPIConfig(t *testing.T) {
	config := api.NewConfig()
	config.Clusters["cluster"] = &api.Cluster{Server: "https://prod.example.test"}
	config.Contexts["team/prod"] = &api.Context{Cluster: "cluster", AuthInfo: "signs-in-with-a-token"}
	config.Contexts["broken"] = &api.Context{Cluster: "nowhere"}

	contexts, errs := LoadContextsFromAPIConfig(config, true)
	expectContexts(t, contexts, "team--prod")
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "broken") {
		t.Errorf("errors = %v, want one about the broken context", errs)
	}
}
