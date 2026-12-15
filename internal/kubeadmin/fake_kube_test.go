package kubeadmin

import (
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/mingjiezxc/a2a-agent-hub/internal/kube"
)

type recordedRequest struct {
	Method      string
	Path        string
	Query       string
	ContentType string
	Accept      string
	DryRun      string
	Force       string
	Body        string
}

// fakeKube is a very small Kubernetes API double used by unit tests. It stores
// objects by REST path and implements the subset the Kube Admin client uses.
type fakeKube struct {
	t         *testing.T
	mu        sync.Mutex
	objects   map[string]map[string]any
	requests  []recordedRequest
	resources map[string][]string
}

func newFakeKube(t *testing.T) (*kube.Client, *fakeKube) {
	t.Helper()
	f := &fakeKube{
		t:       t,
		objects: map[string]map[string]any{},
		resources: map[string][]string{
			"api/v1":                       {"services", "configmaps", "secrets", "namespaces"},
			"apps/v1":                      {"deployments"},
			"networking.k8s.io/v1":         {"ingresses"},
			"gateway.networking.k8s.io/v1": {"gatewayclasses", "gateways", "httproutes"},
			"api.kagent.dev/v1alpha3":      {"agents", "agenttemplates", "modelconfigs", "remotemcpservers", "egresspolicies"},
			"agentgateway.dev/v1alpha1":    {"agentgatewaymodels", "agentgatewaybackends", "agentgatewaypolicies"},
		},
	}
	srv := httptest.NewTLSServer(f)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	client, err := kube.NewClient(kube.Config{
		APIServer: srv.URL, RootCAs: pool,
		Token: func() (string, error) { return "test-token", nil },
	})
	if err != nil {
		t.Fatalf("new kube client: %v", err)
	}
	t.Cleanup(srv.Close)
	return client, f
}

func (f *fakeKube) seed(path string, obj map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objects[path] = deepCopy(obj).(map[string]any)
}

func (f *fakeKube) get(path string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	obj, ok := f.objects[path]
	if !ok {
		return nil
	}
	return deepCopy(obj).(map[string]any)
}

func (f *fakeKube) recorded() []recordedRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedRequest(nil), f.requests...)
}

func (f *fakeKube) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, recordedRequest{
		Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery,
		ContentType: r.Header.Get("Content-Type"), Accept: r.Header.Get("Accept"),
		DryRun: r.URL.Query().Get("dryRun"), Force: r.URL.Query().Get("force"),
		Body: string(body),
	})
	path := r.URL.Path
	if r.Method == http.MethodPost && path == "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews" {
		writeFakeJSON(w, http.StatusCreated, map[string]any{
			"kind":   "SelfSubjectAccessReview",
			"status": map[string]any{"allowed": true},
		})
		return
	}
	if resources, ok := discoveryResources(path); ok {
		items := []map[string]any{}
		for _, name := range f.resources[resources] {
			items = append(items, map[string]any{"name": name})
		}
		parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
		gv := strings.Join(parts, "/")
		writeFakeJSON(w, http.StatusOK, map[string]any{
			"kind": "APIResourceList", "groupVersion": gv, "resources": items,
		})
		return
	}
	last := lastSegment(path)
	switch r.Method {
	case http.MethodGet:
		if knownPlural(last) {
			f.list(w, r, path)
			return
		}
		obj, ok := f.objects[path]
		if !ok {
			writeFakeError(w, http.StatusNotFound, "NotFound", "object not found")
			return
		}
		if strings.Contains(r.Header.Get("Accept"), "PartialObjectMetadata") {
			meta, _ := obj["metadata"].(map[string]any)
			writeFakeJSON(w, http.StatusOK, map[string]any{
				"apiVersion": "meta.k8s.io/v1", "kind": "PartialObjectMetadata", "metadata": meta,
			})
			return
		}
		writeFakeJSON(w, http.StatusOK, obj)
	case http.MethodPost:
		var obj map[string]any
		if json.Unmarshal(body, &obj) != nil {
			writeFakeError(w, http.StatusBadRequest, "BadRequest", "invalid JSON")
			return
		}
		name := metaString(obj, "name")
		objPath := path + "/" + name
		if _, exists := f.objects[objPath]; exists {
			writeFakeError(w, http.StatusConflict, "AlreadyExists", "object exists")
			return
		}
		setMetaString(obj, "resourceVersion", "1")
		f.objects[objPath] = deepCopy(obj).(map[string]any)
		writeFakeJSON(w, http.StatusCreated, obj)
	case http.MethodPatch:
		existing, exists := f.objects[path]
		if !exists {
			if r.Header.Get("Content-Type") != "application/apply-patch+yaml" {
				writeFakeError(w, http.StatusNotFound, "NotFound", "object not found")
				return
			}
		}
		var patch map[string]any
		if json.Unmarshal(body, &patch) != nil {
			writeFakeError(w, http.StatusBadRequest, "BadRequest", "invalid JSON")
			return
		}
		if exists {
			gotRV := metaString(patch, "resourceVersion")
			if gotRV != "" && gotRV != metaString(existing, "resourceVersion") {
				writeFakeError(w, http.StatusConflict, "Conflict", "resourceVersion conflict")
				return
			}
		}
		var result map[string]any
		if r.Header.Get("Content-Type") == "application/merge-patch+json" {
			result = deepCopy(existing).(map[string]any)
			mergePatch(result, patch)
		} else {
			if exists {
				result = deepCopy(existing).(map[string]any)
			} else {
				result = map[string]any{}
			}
			mergeApply(result, patch)
		}
		rv := 1
		if exists {
			rv, _ = strconv.Atoi(metaString(existing, "resourceVersion"))
			rv++
		}
		setMetaString(result, "resourceVersion", strconv.Itoa(rv))
		if r.URL.Query().Get("dryRun") == "" {
			f.objects[path] = deepCopy(result).(map[string]any)
		}
		writeFakeJSON(w, http.StatusOK, result)
	case http.MethodDelete:
		if _, ok := f.objects[path]; !ok {
			writeFakeError(w, http.StatusNotFound, "NotFound", "object not found")
			return
		}
		delete(f.objects, path)
		writeFakeJSON(w, http.StatusOK, map[string]any{"kind": "Status", "status": "Success"})
	default:
		writeFakeError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
	}
}

func (f *fakeKube) list(w http.ResponseWriter, r *http.Request, path string) {
	metadataOnly := strings.Contains(r.Header.Get("Accept"), "PartialObjectMetadataList")
	items := []any{}
	for objPath, obj := range f.objects {
		collection := objPath[:strings.LastIndex(objPath, "/")]
		allNS := regexp.MustCompile(`/namespaces/[^/]+`).ReplaceAllString(collection, "")
		if collection != path && allNS != path {
			continue
		}
		if metadataOnly {
			meta, _ := obj["metadata"].(map[string]any)
			items = append(items, map[string]any{
				"apiVersion": "meta.k8s.io/v1", "kind": "PartialObjectMetadata", "metadata": meta,
			})
			continue
		}
		items = append(items, deepCopy(obj))
	}
	writeFakeJSON(w, http.StatusOK, map[string]any{"kind": "List", "metadata": map[string]any{}, "items": items})
}

func discoveryResources(path string) (string, bool) {
	switch path {
	case "/api/v1", "/api/v1/":
		return "api/v1", true
	case "/apis/apps/v1":
		return "apps/v1", true
	case "/apis/networking.k8s.io/v1":
		return "networking.k8s.io/v1", true
	case "/apis/gateway.networking.k8s.io/v1":
		return "gateway.networking.k8s.io/v1", true
	case "/apis/api.kagent.dev/v1alpha3":
		return "api.kagent.dev/v1alpha3", true
	case "/apis/agentgateway.dev/v1alpha1":
		return "agentgateway.dev/v1alpha1", true
	default:
		return "", false
	}
}

var knownPlurals = map[string]bool{
	"services": true, "configmaps": true, "secrets": true, "namespaces": true,
	"deployments": true, "ingresses": true, "gatewayclasses": true, "gateways": true,
	"httproutes": true, "agents": true, "agenttemplates": true, "modelconfigs": true,
	"remotemcpservers": true, "egresspolicies": true,
	"agentgatewaymodels": true, "agentgatewaybackends": true, "agentgatewaypolicies": true,
}

func knownPlural(name string) bool { return knownPlurals[name] }

func lastSegment(path string) string {
	if i := strings.LastIndex(path, "/"); i >= 0 {
		return path[i+1:]
	}
	return path
}

func writeFakeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeFakeError(w http.ResponseWriter, status int, reason, message string) {
	writeFakeJSON(w, status, map[string]any{
		"kind": "Status", "apiVersion": "v1", "status": "Failure",
		"reason": reason, "message": message, "code": status,
	})
}

func metaString(obj map[string]any, key string) string {
	meta, _ := obj["metadata"].(map[string]any)
	value, _ := meta[key].(string)
	return value
}

func setMetaString(obj map[string]any, key, value string) {
	meta, ok := obj["metadata"].(map[string]any)
	if !ok {
		meta = map[string]any{}
		obj["metadata"] = meta
	}
	meta[key] = value
}

func mergePatch(dst, patch map[string]any) {
	for key, value := range patch {
		if value == nil {
			delete(dst, key)
			continue
		}
		if patchMap, ok := value.(map[string]any); ok {
			if dstMap, ok := dst[key].(map[string]any); ok {
				mergePatch(dstMap, patchMap)
				continue
			}
		}
		dst[key] = deepCopy(value)
	}
}

func mergeApply(dst, patch map[string]any) {
	for key, value := range patch {
		if key == "metadata" {
			patchMeta, _ := value.(map[string]any)
			dstMeta, ok := dst["metadata"].(map[string]any)
			if !ok {
				dstMeta = map[string]any{}
				dst["metadata"] = dstMeta
			}
			for mk, mv := range patchMeta {
				if mk == "labels" || mk == "annotations" {
					pm, _ := mv.(map[string]any)
					dm, ok := dstMeta[mk].(map[string]any)
					if !ok {
						dm = map[string]any{}
						dstMeta[mk] = dm
					}
					for k, v := range pm {
						dm[k] = deepCopy(v)
					}
					continue
				}
				dstMeta[mk] = deepCopy(mv)
			}
			continue
		}
		dst[key] = deepCopy(value)
	}
}

func deepCopy(value any) any {
	raw, _ := json.Marshal(value)
	var out any
	_ = json.Unmarshal(raw, &out)
	return out
}

func object(apiVersion, kind, namespace, name string, fields map[string]any) map[string]any {
	meta := map[string]any{"name": name}
	if namespace != "" {
		meta["namespace"] = namespace
	}
	out := map[string]any{"apiVersion": apiVersion, "kind": kind, "metadata": meta}
	for k, v := range fields {
		if k == "metadata" {
			if extra, ok := v.(map[string]any); ok {
				for mk, mv := range extra {
					meta[mk] = mv
				}
			}
			continue
		}
		out[k] = v
	}
	return out
}

func secretObject(namespace, name, typ string, values map[string]string, meta map[string]any) map[string]any {
	data := map[string]any{}
	for key, value := range values {
		data[key] = base64.StdEncoding.EncodeToString([]byte(value))
	}
	return object("v1", "Secret", namespace, name, map[string]any{
		"metadata": meta, "type": typ, "data": data,
	})
}

func mustPath(parts ...string) string {
	return "/" + strings.Join(parts, "/")
}

func formattedError(format string, args ...any) string { return fmt.Sprintf(format, args...) }
