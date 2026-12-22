// Command passkeyproof is a test page for passkey answers (docs/passkey-answers.md), on localhost only: it makes a
// passkey, shows the sessions of this machine that wait, signs an answer in the browser and puts it on the bus.
// It stands in for a real dashboard and, like one, is not trusted: it cannot sign, and the session's
// machine checks everything again. It is not part of the released program.
package main

import (
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"html/template"
	"io"
	"log"
	"net/http"
	"sort"
	"strings"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/hook"
	"github.com/baditaflorin/aivoicebus/internal/identity"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/person"
)

//go:embed index.html page.js page.css challenge.js
var files embed.FS

func main() {
	port := flag.Int("port", 8099, "port on localhost")
	bin := flag.String("bin", "aivoicebus", "the aivoicebus the page tells the person to run")
	flag.Parse()
	config.LoadEnvFile()
	c, err := client.FromEnv()
	if err != nil {
		log.Fatal(err)
	}
	me := msg.HostOf(identity.Me()) + "/passkeyproof"
	host := fmt.Sprintf("localhost:%d", *port)
	page := template.Must(template.ParseFS(files, "index.html"))

	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(files))
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { _ = page.Execute(w, *bin) })
	mux.HandleFunc("GET /turns", func(w http.ResponseWriter, r *http.Request) {
		ts, err := hook.Turns()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		out := []hook.Turn{}
		for _, t := range ts {
			out = append(out, t)
		}
		sort.Slice(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
		_ = json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("POST /answer", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			To         string        `json:"to"`
			Text       string        `json:"text"`
			Answer     person.Answer `json:"answer"`
			KID        string        `json:"kid"`
			ClientData []byte        `json:"client_data"`
			AuthData   []byte        `json:"auth_data"`
			Sig        []byte        `json:"sig"`
		}
		if r.Header.Get("Origin") != "http://"+host || json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&q) != nil {
			http.Error(w, "not a request of this page", http.StatusBadRequest)
			return
		}
		q.Answer.Text = q.Text
		body, err := person.AnswerBody(q.Answer, q.KID, q.ClientData, q.AuthData, q.Sig)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		m, err := c.Send(msg.Message{ID: msg.NewID(), From: me, To: q.To, Body: body})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		fmt.Fprint(w, m.ID)
	})
	mux.HandleFunc("GET /reply", func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("id")
		ms, _ := c.Thread(id)
		for _, m := range ms {
			if m.Re == id && m.Verified == msg.VerifiedSigned && (m.Body == "delivered" || strings.HasPrefix(m.Body, "refused: ")) {
				fmt.Fprint(w, m.Body)
				return
			}
		}
	})
	log.Printf("open http://%s", host)
	log.Fatal(http.ListenAndServe("127.0.0.1:"+fmt.Sprint(*port), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host { // another name for this address is another site's page
			http.Error(w, "open http://"+host, http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'")
		w.Header().Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	})))
}
