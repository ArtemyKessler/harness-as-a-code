package ghci

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

type comment struct {
	ID   int    `json:"id"`
	Body string `json:"body"`
	User struct {
		Login string `json:"login"`
	} `json:"user"`
}

type fakeGH struct {
	mu       sync.Mutex
	comments []comment
	status   int // forced status for writes
	posts    int
	patches  []int
}

func (f *fakeGH) server(t *testing.T) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(401)
			return
		}
		switch {
		case r.Method == "GET" && r.URL.Path == "/repos/acme/app/issues/7/comments":
			page, _ := strconv.Atoi(r.URL.Query().Get("page"))
			per, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
			lo, hi := (page-1)*per, page*per
			if lo > len(f.comments) {
				lo = len(f.comments)
			}
			if hi > len(f.comments) {
				hi = len(f.comments)
			}
			json.NewEncoder(w).Encode(f.comments[lo:hi])
		case r.Method == "POST" && r.URL.Path == "/repos/acme/app/issues/7/comments":
			if f.status != 0 {
				w.WriteHeader(f.status)
				return
			}
			var c comment
			json.NewDecoder(r.Body).Decode(&c)
			c.ID = 1000 + len(f.comments)
			c.User.Login = "github-actions[bot]"
			f.comments = append(f.comments, c)
			f.posts++
			w.WriteHeader(201)
		case r.Method == "PATCH" && strings.HasPrefix(r.URL.Path, "/repos/acme/app/issues/comments/"):
			if f.status != 0 {
				w.WriteHeader(f.status)
				return
			}
			id, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/repos/acme/app/issues/comments/"))
			var c comment
			json.NewDecoder(r.Body).Decode(&c)
			for i := range f.comments {
				if f.comments[i].ID == id {
					f.comments[i].Body = c.Body
				}
			}
			f.patches = append(f.patches, id)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			w.WriteHeader(404)
		}
	}))
}

func newComment(id int, login, body string) comment {
	c := comment{ID: id, Body: body}
	c.User.Login = login
	return c
}

func client(srv *httptest.Server) *Client {
	return &Client{API: srv.URL, Repo: "acme/app", Token: "tok", HTTP: srv.Client()}
}

const marker = "<!-- hac-plan -->"

func TestUpsertCreates(t *testing.T) {
	f := &fakeGH{}
	srv := f.server(t)
	defer srv.Close()
	if err := client(srv).UpsertComment(context.Background(), 7, marker, marker+"\nbody", true); err != nil {
		t.Fatal(err)
	}
	if f.posts != 1 || f.comments[0].Body != marker+"\nbody" {
		t.Fatalf("%+v", f.comments)
	}
}

func TestUpsertUpdatesOwn(t *testing.T) {
	f := &fakeGH{comments: []comment{newComment(1, "mallory", marker+"\nfake"), newComment(2, "github-actions[bot]", marker+"\nold")}}
	srv := f.server(t)
	defer srv.Close()
	if err := client(srv).UpsertComment(context.Background(), 7, marker, marker+"\nnew", true); err != nil {
		t.Fatal(err)
	}
	if f.posts != 0 || len(f.patches) != 1 || f.patches[0] != 2 || f.comments[0].Body != marker+"\nfake" {
		t.Fatalf("posts %d patches %v %+v", f.posts, f.patches, f.comments)
	}
}

func TestUpsertPaginates(t *testing.T) {
	f := &fakeGH{}
	for i := 0; i < 150; i++ {
		f.comments = append(f.comments, newComment(i+1, "someone", fmt.Sprint(i)))
	}
	f.comments = append(f.comments, newComment(500, "github-actions[bot]", marker+"\nold"))
	srv := f.server(t)
	defer srv.Close()
	if err := client(srv).UpsertComment(context.Background(), 7, marker, marker+"\nnew", true); err != nil {
		t.Fatal(err)
	}
	if len(f.patches) != 1 || f.patches[0] != 500 {
		t.Fatalf("patches %v posts %d", f.patches, f.posts)
	}
}

func TestNoChangesDoesNotCreate(t *testing.T) {
	f := &fakeGH{}
	srv := f.server(t)
	defer srv.Close()
	if err := client(srv).UpsertComment(context.Background(), 7, marker, marker+"\nnothing", false); err != nil {
		t.Fatal(err)
	}
	if f.posts != 0 {
		t.Fatal("created a comment for an unchanged environment")
	}
}

func TestForbidden(t *testing.T) {
	f := &fakeGH{status: 403}
	srv := f.server(t)
	defer srv.Close()
	err := client(srv).UpsertComment(context.Background(), 7, marker, marker+"\nx", true)
	if !errors.Is(err, ErrForbidden) {
		t.Fatalf("err %v", err)
	}
}

func TestFromEnv(t *testing.T) {
	ev := filepath.Join(t.TempDir(), "event.json")
	os.WriteFile(ev, []byte(`{"pull_request":{"number":7}}`), 0o644)
	env := map[string]string{"GITHUB_TOKEN": "tok", "GITHUB_REPOSITORY": "acme/app", "GITHUB_API_URL": "https://api.example", "GITHUB_EVENT_PATH": ev}
	c, pr, err := FromEnv(func(k string) string { return env[k] })
	if err != nil || pr != 7 || c.Repo != "acme/app" || c.API != "https://api.example" {
		t.Fatalf("%+v %d %v", c, pr, err)
	}
	os.WriteFile(ev, []byte(`{"ref":"refs/heads/main"}`), 0o644)
	if _, pr, err := FromEnv(func(k string) string { return env[k] }); err != nil || pr != 0 {
		t.Fatalf("push event: %d %v", pr, err)
	}
}
