package sagemcom

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

func TestSessionSigningAndReauthentication(t *testing.T) {
	logins, reads := 0, 0
	var nonce string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/cgi/json-req" {
			t.Error("wrong path")
		}
		if err := r.ParseForm(); err != nil {
			t.Error(err)
			return
		}
		var payload struct {
			Request struct {
				ID      uint64   `json:"id"`
				Session string   `json:"session-id"`
				CNonce  uint64   `json:"cnonce"`
				Auth    string   `json:"auth-key"`
				Actions []action `json:"actions"`
			} `json:"request"`
		}
		if err := json.Unmarshal([]byte(r.Form.Get("req")), &payload); err != nil {
			t.Error(err)
			return
		}
		q := payload.Request
		expected := hash(hash("admin:"+nonce+":"+hash("secret")) + ":" + strconv.FormatUint(q.ID, 10) + ":" + strconv.FormatUint(q.CNonce, 10) + ":JSON:/cgi/json-req")
		if q.Auth != expected {
			t.Error("invalid signature")
		}
		w.Header().Set("Content-Type", "application/json")
		switch q.Actions[0].Method {
		case "logIn":
			logins++
			nonce = "servernonce"
			fmt.Fprint(w, `{"reply":{"error":{"code":16777216},"actions":[{"id":0,"error":{"code":16777238},"callbacks":[{"result":{"code":16777238},"parameters":{"id":"123","nonce":"servernonce"}}]}]}}`)
		case "getValue":
			reads++
			if reads == 1 {
				nonce = ""
				fmt.Fprint(w, `{"reply":{"error":{"code":16777219}}}`)
				return
			}
			fmt.Fprint(w, `{"reply":{"error":{"code":16777236},"actions":[{"id":0,"error":{"code":16777238},"callbacks":[{"result":{"code":16777238},"parameters":{"value":42}}]},{"id":1,"error":{"code":16777242}}]}}`)
		case "logOut":
			fmt.Fprint(w, `{"reply":{"error":{"code":16777216}}}`)
		default:
			t.Error("unexpected operation")
		}
	}))
	defer server.Close()
	c := New(server.URL, "admin", "secret")
	values, failures, err := c.Read(context.Background(), []string{"a", "b"})
	if err != nil || string(values["a"]) != "42" || failures["b"] == nil || logins != 2 || reads != 2 {
		t.Fatalf("unexpected results: %v %v %v, logins %d reads %d", values, failures, err, logins, reads)
	}
	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestRejectRedirect(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://example.com/", http.StatusFound)
	}))
	defer s.Close()
	_, _, err := New(s.URL, "u", "p").Read(context.Background(), []string{"x"})
	if err == nil {
		t.Fatal("redirect accepted")
	}
}
