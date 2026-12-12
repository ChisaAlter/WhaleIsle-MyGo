package projectflow

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type requestQueueTransport func(*http.Request) (*http.Response, error)

func (f requestQueueTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRequestSearchVisitsScopedPagesAndRejectsForeignRows(t *testing.T) {
	for _, foreign := range []bool{false, true} {
		var calls []string
		client := Client{Origin: "http://127.0.0.1:1", HTTP: &http.Client{Transport: requestQueueTransport(func(req *http.Request) (*http.Response, error) {
			var q struct {
				RPCID, Method string
				Payload       map[string]string
			}
			if err := json.NewDecoder(req.Body).Decode(&q); err != nil {
				t.Fatal(err)
			}
			if q.Method != "requests/list" || req.URL.Path != "/dsh-project/requests/list" || q.Payload["projectId"] != "p" {
				t.Fatalf("search escaped the scoped directory read: %#v", q)
			}
			kind, cursor := q.Payload["kind"], q.Payload["cursor"]
			calls = append(calls, kind+"/"+cursor)
			var page RequestPage
			switch kind + "/" + cursor {
			case "current/":
				next := "one"
				page = RequestPage{Items: []RequestCard{{ID: "one", ProjectID: "p", Revision: 1, Title: "Unrelated"}}, Total: 2, NextCursor: &next}
			case "current/one":
				p := "p"
				if foreign {
					p = "different"
				}
				page = RequestPage{Items: []RequestCard{{ID: "two", ProjectID: p, Revision: 2, Title: "Far page", GoalPreview: "Inspect the PORT"}}, Total: 2}
			case "archived/":
				page = RequestPage{Items: []RequestCard{{ID: "old", ProjectID: "p", Revision: 3, Title: "Port record"}}, Total: 1}
			case "completed/", "cancelled/":
			default:
				t.Fatalf("unexpected page: %s/%s", kind, cursor)
			}
			body, _ := json.Marshal(map[string]any{"type": "server-response", "rpcId": q.RPCID, "result": map[string]any{"ok": true, "value": page}})
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
		})}}
		got, err := client.SearchRequests(context.Background(), "p", " PORT ")
		if foreign {
			if err == nil || len(got.Hits) != 0 || len(calls) != 2 {
				t.Fatalf("foreign row allowed partial disclosure or later reads: %+v / %v / %v", got, err, calls)
			}
		} else if err != nil || got.Partial || got.Pages != 5 || len(got.Hits) != 2 ||
			got.Hits[0].ID != "two" || got.Hits[1].Kind != "archived" ||
			strings.Join(calls, ",") != "current/,current/one,completed/,cancelled/,archived/" {
			t.Fatalf("search missed a farther or archived match: %+v / %v / %v", got, err, calls)
		}
	}
}

func TestRequestQueueUsesSourceProjectionAndRevisionContract(t *testing.T) {
	changes := 0
	available := true
	client := Client{Origin: "http://127.0.0.1:1", HTTP: &http.Client{Transport: requestQueueTransport(func(r *http.Request) (*http.Response, error) {
		var q struct {
			Method, RPCID string
			Payload       map[string]any
		}
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			t.Fatal(err)
		}
		if r.URL.Path != "/dsh-project/"+q.Method || q.Payload["projectId"] != "project" {
			t.Fatal("wrong queue route/project", q)
		}
		var value any
		switch q.Method {
		case "detail":
			project := map[string]any{"id": "project"}
			if available {
				project["queue"] = map[string]any{"active": map[string]any{"id": "request", "revision": 3}, "queued": []any{map[string]any{"id": "queued", "revision": 2, "position": 1}}, "paused": true}
			}
			value = map[string]any{"project": project}
		case "requests/queue":
			changes++
			if q.Payload["requestId"] != "request" || q.Payload["requestRevision"] != float64(3) || q.Payload["action"] != "move" || q.Payload["beforeRequestId"] != "queued" {
				t.Fatalf("changed source payload: %#v", q.Payload)
			}
			value = map[string]any{"requestId": "request", "queue": map[string]any{"state": "queued", "position": 1}, "projectQueue": map[string]any{"queued": []any{map[string]any{"id": "request", "revision": 3}}}}
		default:
			t.Fatal("invented queue endpoint", q.Method)
		}
		body, _ := json.Marshal(map[string]any{"type": "server-response", "rpcId": q.RPCID, "result": map[string]any{"ok": true, "value": value}})
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
	})}}
	queue, err := client.RequestQueue(context.Background(), "project")
	if err != nil || queue.Active.ID != "request" || len(queue.Queued) != 1 || !queue.Paused {
		t.Fatal(queue, err)
	}
	result, err := client.ChangeRequestQueue(context.Background(), "project", RequestQueueChange{RequestID: "request", RequestRevision: 3, Action: "move", BeforeRequestID: "queued"})
	if err != nil || result.Queue.Position != 1 || result.ProjectQueue.Queued[0].ID != "request" {
		t.Fatal(result, err)
	}
	for _, bad := range []RequestQueueChange{{RequestID: "request", Action: "cancel"}, {RequestID: "request", RequestRevision: 3, Action: "moveUp"}, {RequestID: "request", RequestRevision: 3, Action: "cancel", BeforeRequestID: "queued"}} {
		if _, err := client.ChangeRequestQueue(context.Background(), "project", bad); err == nil {
			t.Fatal("invalid queue contract was sent")
		}
	}
	if changes != 1 {
		t.Fatal("invalid queue action mutated fixture")
	}
	available = false
	if _, err := client.RequestQueue(context.Background(), "project"); err == nil {
		t.Fatal("missing capability silently became an empty queue")
	}
}
