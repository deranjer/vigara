package dockerapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestStackVolumeCleanup(t *testing.T) {
	project := "media"
	volume := func(name, key string) volumeJSON {
		return volumeJSON{Name: name, CreatedAt: "2025-01-01T00:00:00Z", Driver: "local", Scope: "local",
			Labels: map[string]string{"com.docker.compose.project": project, "com.docker.compose.volume": key}}
	}
	owned := volume("media_data", "data")
	external := volume("shared_external", "external")
	shared := volume("media_shared", "shared")
	hostBacked := volume("media_host", "host")
	hostBacked.Options = map[string]string{"device": "/data"}
	anonymous := volume("anonymous", "")
	anonymous.Labels = map[string]string{"com.docker.volume.anonymous": ""}
	unclaimed := volume("unclaimed", "")
	unclaimed.Labels = nil
	changed := owned
	changed.CreatedAt = "2025-01-02T00:00:00Z"
	var deletes []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/"+apiVersion)
		switch {
		case path == "/containers/json" && r.URL.Query().Get("all") == "1":
			w.Write([]byte(`[
				{"Labels":{"com.docker.compose.project":"media"},"Mounts":[
					{"Type":"bind","Source":"/srv/media"},
					{"Type":"volume","Name":"anonymous"},
					{"Type":"volume","Name":"unclaimed"},
					{"Type":"volume","Name":"media_shared"}]},
				{"Labels":{"com.docker.compose.project":"other"},"Mounts":[{"Type":"volume","Name":"media_shared"}]}
			]`))
		case path == "/volumes":
			json.NewEncoder(w).Encode(map[string]any{"Volumes": []volumeJSON{owned, shared, external, hostBacked, anonymous, unclaimed}})
		case r.Method == "GET" && path == "/volumes/media_data":
			json.NewEncoder(w).Encode(changed)
		case r.Method == "GET" && path == "/volumes/anonymous":
			json.NewEncoder(w).Encode(anonymous)
		case r.Method == "DELETE" && path == "/volumes/anonymous" && r.URL.Query().Get("force") == "":
			deletes = append(deletes, path)
			w.WriteHeader(http.StatusConflict)
		default:
			t.Errorf("unexpected Docker request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client, err := New(server.URL, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	config := map[string]ComposeVolumeDefinition{
		"data":     {Name: owned.Name},
		"shared":   {Name: shared.Name},
		"external": {Name: external.Name, External: true},
		"host":     {Name: hostBacked.Name},
	}
	preview, candidates, err := client.StackStorage(t.Context(), project, config)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(preview.Volumes, []string{"anonymous", "media_data"}) ||
		!reflect.DeepEqual(preview.Kept, []string{"media_host", "media_shared", "shared_external", "unclaimed"}) ||
		!reflect.DeepEqual(preview.BindPaths, []string{"/srv/media"}) {
		t.Fatalf("unexpected preview: %+v", preview)
	}
	if client.RemoveStackVolume(t.Context(), owned.Name, candidates[owned.Name]) {
		t.Fatal("removed a replacement volume")
	}
	if client.RemoveStackVolume(t.Context(), anonymous.Name, candidates[anonymous.Name]) {
		t.Fatal("reported removal after Docker rejected an in-use volume")
	}
	if !reflect.DeepEqual(deletes, []string{"/volumes/anonymous"}) {
		t.Fatalf("unexpected deletes: %v", deletes)
	}
	_, candidates, err = client.StackStorage(t.Context(), project, nil)
	if err != nil || len(candidates) != 0 {
		t.Fatalf("eligible volumes without deployment evidence: %v, %v", candidates, err)
	}
}
