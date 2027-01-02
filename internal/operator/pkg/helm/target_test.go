package helm

import (
	"errors"
	"testing"

	"github.com/agentkube/operator/pkg/cache"
	"helm.sh/helm/v3/pkg/kube"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/client-go/tools/clientcmd/api"
)

func kubeconfigFor(namespace string) clientcmd.ClientConfig {
	config := api.NewConfig()
	config.Clusters["prod"] = &api.Cluster{Server: "https://127.0.0.1:1"}
	config.AuthInfos["me"] = &api.AuthInfo{}
	config.Contexts["prod"] = &api.Context{Cluster: "prod", AuthInfo: "me", Namespace: namespace}
	config.CurrentContext = "prod"

	return clientcmd.NewDefaultClientConfig(*config, &clientcmd.ConfigOverrides{})
}

// Helm asks this loader where to put an object whose template names no
// namespace, so it has to answer with the release's own namespace.
func TestObjectsWithoutANamespaceGoWithTheirRelease(t *testing.T) {
	for _, test := range []struct{ kubeconfig, release, want string }{
		{"", "monitoring", "monitoring"},
		{"team-a", "monitoring", "monitoring"},
		{"team-a", "", "team-a"},
		{"", "", "default"},
	} {
		config, err := NewActionConfig(kubeconfigFor(test.kubeconfig), test.release)
		if err != nil {
			t.Fatal(err)
		}

		got, _, err := config.KubeClient.(*kube.Client).Factory.ToRawKubeConfigLoader().Namespace()
		if err != nil || got != test.want {
			t.Errorf("kubeconfig %q, release %q: namespace = %q (%v), want %q",
				test.kubeconfig, test.release, got, err, test.want)
		}
	}
}

func TestStatusBelongsToOneClusterAndNamespace(t *testing.T) {
	store := cache.New[interface{}]()
	handler := func(cluster, namespace string) *Handler {
		h, err := NewHandler(kubeconfigFor(""), store, cluster, namespace)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}

	if err := handler("prod", "monitoring").SetReleaseStatus("install", "web", Failed, errors.New("no room")); err != nil {
		t.Fatal(err)
	}
	expectOutcome(t, handler("prod", "monitoring"), "install", "web", Failed)

	for _, other := range []*Handler{handler("staging", "monitoring"), handler("prod", "shop")} {
		if status, err := other.GetReleaseStatus("install", "web"); !errors.Is(err, cache.ErrNotFound) {
			t.Errorf("status = %+v (%v), want none", status, err)
		}
	}
}
