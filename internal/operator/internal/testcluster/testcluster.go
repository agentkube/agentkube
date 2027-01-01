// Package testcluster is a small stand-in for a Kubernetes API server.
//
// Most of the operator builds its own client from a cluster address, so the
// fake clients that come with client-go cannot be handed to it. This server
// keeps objects in memory and answers the get, list, create and delete calls
// made by real clients. It listens on a free port on this machine only.
//
// It is for tests: nothing in the app imports it.
package testcluster

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/agentkube/operator/pkg/kubeconfig"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd/api"
)

// Cluster is a running stand-in server.
type Cluster struct {
	t      testing.TB
	server *httptest.Server

	lock    sync.Mutex
	objects map[schema.GroupVersionResource]map[string]*unstructured.Unstructured
	fixed   map[string]http.HandlerFunc
}

// New starts a server holding the given objects. It stops with the test.
func New(t testing.TB, objects ...runtime.Object) *Cluster {
	t.Helper()

	cluster := &Cluster{
		t:       t,
		objects: map[schema.GroupVersionResource]map[string]*unstructured.Unstructured{},
		fixed:   map[string]http.HandlerFunc{},
	}
	cluster.Add(objects...)
	cluster.server = httptest.NewServer(http.HandlerFunc(cluster.serve))
	t.Cleanup(cluster.server.Close)

	return cluster
}

// Config returns the connection details for the server. Clients made from it
// do not slow themselves down, as they would for a real cluster.
func (c *Cluster) Config() *rest.Config {
	return &rest.Config{Host: c.server.URL, QPS: -1}
}

// Context returns the server as a cluster the operator has loaded.
func (c *Cluster) Context(name string) *kubeconfig.Context {
	return &kubeconfig.Context{
		Name:        name,
		KubeContext: &api.Context{Cluster: name, AuthInfo: name},
		Cluster:     &api.Cluster{Server: c.server.URL},
		AuthInfo:    &api.AuthInfo{},
	}
}

// Store returns a context store that holds only this server.
func (c *Cluster) Store(name string) kubeconfig.ContextStore {
	c.t.Helper()

	store := kubeconfig.NewContextStore()
	if err := store.AddContext(c.Context(name)); err != nil {
		c.t.Fatal(err)
	}

	return store
}

// Add puts objects in the cluster, replacing any with the same name.
func (c *Cluster) Add(objects ...runtime.Object) {
	c.t.Helper()
	c.lock.Lock()
	defer c.lock.Unlock()

	for _, object := range objects {
		item, err := toUnstructured(object)
		if err != nil {
			c.t.Fatal(err)
		}
		resource, _ := meta.UnsafeGuessKindToResource(item.GroupVersionKind())
		c.put(resource, item)
	}
}

// Serve answers one path with a fixed JSON value.
func (c *Cluster) Serve(path string, value any) {
	c.Handle(path, func(w http.ResponseWriter, _ *http.Request) { reply(w, http.StatusOK, value) })
}

// ServeTypes tells clients which resource types the cluster has. The keys are
// group versions such as "v1" and "apps/v1".
func (c *Cluster) ServeTypes(types map[string][]metav1.APIResource) {
	groups := metav1.APIGroupList{}
	for groupVersion, resources := range types {
		list := metav1.APIResourceList{GroupVersion: groupVersion, APIResources: resources}
		group, version, named := strings.Cut(groupVersion, "/")
		if !named {
			c.Serve("/api/"+groupVersion, list)
			continue
		}
		c.Serve("/apis/"+groupVersion, list)
		groups.Groups = append(groups.Groups, metav1.APIGroup{
			Name:     group,
			Versions: []metav1.GroupVersionForDiscovery{{GroupVersion: groupVersion, Version: version}},
		})
	}
	c.Serve("/api", metav1.APIVersions{Versions: []string{"v1"}})
	c.Serve("/apis", groups)
}

// Type describes one resource type for ServeTypes. It can be read and listed.
func Type(name, kind string, namespaced bool) metav1.APIResource {
	return metav1.APIResource{Name: name, Kind: kind, Namespaced: namespaced, Verbs: []string{"get", "list"}}
}

// Handle answers one path with a function.
func (c *Cluster) Handle(path string, handler http.HandlerFunc) {
	c.lock.Lock()
	defer c.lock.Unlock()
	c.fixed[path] = handler
}

// Names lists what the cluster holds of one resource, as "namespace/name".
func (c *Cluster) Names(resource schema.GroupVersionResource) []string {
	c.lock.Lock()
	defer c.lock.Unlock()

	return sortedKeys(c.objects[resource])
}

func toUnstructured(object runtime.Object) (*unstructured.Unstructured, error) {
	if item, ok := object.(*unstructured.Unstructured); ok {
		return item.DeepCopy(), nil
	}

	kinds, _, err := scheme.Scheme.ObjectKinds(object)
	if err != nil {
		return nil, err
	}
	content, err := runtime.DefaultUnstructuredConverter.ToUnstructured(object)
	if err != nil {
		return nil, err
	}
	item := &unstructured.Unstructured{Object: content}
	item.SetGroupVersionKind(kinds[0])

	return item, nil
}

// decode reads an object sent by a client. Built-in types can arrive in the
// binary format that Kubernetes uses; anything else is JSON.
func decode(r *http.Request) (*unstructured.Unstructured, error) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	if object, _, err := scheme.Codecs.UniversalDeserializer().Decode(body, nil, nil); err == nil {
		return toUnstructured(object)
	}
	item := &unstructured.Unstructured{}

	return item, json.Unmarshal(body, &item.Object)
}

func (c *Cluster) put(resource schema.GroupVersionResource, item *unstructured.Unstructured) {
	if c.objects[resource] == nil {
		c.objects[resource] = map[string]*unstructured.Unstructured{}
	}
	c.objects[resource][item.GetNamespace()+"/"+item.GetName()] = item
}

func (c *Cluster) serve(w http.ResponseWriter, r *http.Request) {
	c.lock.Lock()
	handler := c.fixed[r.URL.Path]
	c.lock.Unlock()
	if handler != nil {
		handler(w, r)
		return
	}

	resource, namespace, name, ok := parsePath(r.URL.Path)
	if !ok {
		refuse(w, apierrors.NewNotFound(schema.GroupResource{}, r.URL.Path))
		return
	}

	c.lock.Lock()
	defer c.lock.Unlock()

	key := namespace + "/" + name
	switch {
	case r.Method == http.MethodPost:
		c.create(w, r, resource, namespace)
	case r.Method == http.MethodGet && name == "":
		c.list(w, r, resource, namespace)
	case c.objects[resource][key] == nil:
		refuse(w, apierrors.NewNotFound(resource.GroupResource(), name))
	case r.Method == http.MethodGet:
		reply(w, http.StatusOK, c.objects[resource][key])
	case r.Method == http.MethodDelete:
		item := c.objects[resource][key]
		delete(c.objects[resource], key)
		reply(w, http.StatusOK, item)
	default:
		refuse(w, apierrors.NewMethodNotSupported(resource.GroupResource(), r.Method))
	}
}

func (c *Cluster) create(w http.ResponseWriter, r *http.Request, resource schema.GroupVersionResource, namespace string) {
	item, err := decode(r)
	if err != nil {
		refuse(w, apierrors.NewBadRequest(err.Error()))
		return
	}
	if namespace != "" {
		item.SetNamespace(namespace)
	}
	if c.objects[resource][item.GetNamespace()+"/"+item.GetName()] != nil {
		refuse(w, apierrors.NewAlreadyExists(resource.GroupResource(), item.GetName()))
		return
	}
	c.put(resource, item)
	reply(w, http.StatusCreated, item)
}

func (c *Cluster) list(w http.ResponseWriter, r *http.Request, resource schema.GroupVersionResource, namespace string) {
	// A real server answers "not found" for a resource type it does not have.
	if c.objects[resource] == nil && !scheme.Scheme.IsVersionRegistered(resource.GroupVersion()) {
		refuse(w, apierrors.NewNotFound(resource.GroupResource(), ""))
		return
	}

	labelSelector, err := labels.Parse(r.URL.Query().Get("labelSelector"))
	if err != nil {
		refuse(w, apierrors.NewBadRequest(err.Error()))
		return
	}
	fieldSelector, err := fields.ParseSelector(r.URL.Query().Get("fieldSelector"))
	if err != nil {
		refuse(w, apierrors.NewBadRequest(err.Error()))
		return
	}

	items := []any{}
	for _, key := range sortedKeys(c.objects[resource]) {
		item := c.objects[resource][key]
		if (namespace == "" || item.GetNamespace() == namespace) &&
			labelSelector.Matches(labels.Set(item.GetLabels())) && matchesFields(item, fieldSelector) {
			items = append(items, item.Object)
		}
	}

	reply(w, http.StatusOK, map[string]any{
		"apiVersion": resource.GroupVersion().String(),
		"kind":       listKind(resource),
		"metadata":   map[string]any{},
		"items":      items,
	})
}

func matchesFields(item *unstructured.Unstructured, selector fields.Selector) bool {
	values := fields.Set{}
	for _, requirement := range selector.Requirements() {
		value, _, _ := unstructured.NestedString(item.Object, strings.Split(requirement.Field, ".")...)
		values[requirement.Field] = value
	}

	return selector.Matches(values)
}

func listKind(resource schema.GroupVersionResource) string {
	for kind := range scheme.Scheme.KnownTypes(resource.GroupVersion()) {
		if guess, _ := meta.UnsafeGuessKindToResource(resource.GroupVersion().WithKind(kind)); guess == resource {
			return kind + "List"
		}
	}

	return "UnknownList"
}

// parsePath splits /api/v1/... and /apis/<group>/<version>/... addresses.
func parsePath(path string) (resource schema.GroupVersionResource, namespace, name string, ok bool) {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	switch {
	case len(parts) >= 3 && parts[0] == "api":
		resource.Version, parts = parts[1], parts[2:]
	case len(parts) >= 4 && parts[0] == "apis":
		resource.Group, resource.Version, parts = parts[1], parts[2], parts[3:]
	default:
		return resource, "", "", false
	}

	if parts[0] == "namespaces" && len(parts) > 2 {
		namespace, parts = parts[1], parts[2:]
	}
	resource.Resource = parts[0]
	if len(parts) > 1 {
		name = parts[1]
	}

	return resource, namespace, name, len(parts) <= 2
}

func sortedKeys(items map[string]*unstructured.Unstructured) []string {
	keys := make([]string, 0, len(items))
	for key := range items {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	return keys
}

func refuse(w http.ResponseWriter, err *apierrors.StatusError) {
	status := err.Status()
	status.Kind, status.APIVersion = "Status", "v1"
	reply(w, int(status.Code), status)
}

func reply(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
