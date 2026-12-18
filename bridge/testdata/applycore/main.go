// Test-only local controller. It accepts no traffic other than readiness and metrics requests.
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
)

var version = "1.0.0"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "version" {
		fmt.Println("sing-box version", version)
		return
	}
	path := ""
	for i, arg := range os.Args {
		if arg == "-c" && i+1 < len(os.Args) {
			path = os.Args[i+1]
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		os.Exit(1)
	}
	var config struct {
		Outbounds []struct {
			Type      string
			Tag       string
			Outbounds []string
			Default   string
		}
		Mode         string
		Experimental struct {
			API struct {
				Address string `json:"external_controller"`
			} `json:"clash_api"`
		}
	}
	if json.Unmarshal(data, &config) != nil || config.Mode == "invalid" {
		os.Exit(2)
	}
	if os.Args[1] == "check" {
		return
	}
	if config.Mode == "broken" || version == "2.0.0" {
		os.Exit(3)
	}
	http.HandleFunc("/configs", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"mode":"rule"}`) })
	http.HandleFunc("/proxies", func(w http.ResponseWriter, r *http.Request) {
		proxies := map[string]any{}
		for _, o := range config.Outbounds {
			if o.Type != "selector" || len(o.Outbounds) == 0 {
				continue
			}
			now := o.Default
			if now == "" {
				now = o.Outbounds[0]
			}
			if config.Mode == "wrongSelection" {
				now = o.Outbounds[len(o.Outbounds)-1]
			}
			proxies[o.Tag] = map[string]any{"all": o.Outbounds, "now": now}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"proxies": proxies})
	})
	http.HandleFunc("/proxies/", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"delay":15}`) })
	http.HandleFunc("/connections", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"uploadTotal":100,"downloadTotal":200,"connections":[]}`)
	})
	if http.ListenAndServe(config.Experimental.API.Address, nil) != nil {
		os.Exit(4)
	}
}
