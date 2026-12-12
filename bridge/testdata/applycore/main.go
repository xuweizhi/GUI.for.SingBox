// Test-only local controller. It accepts no traffic other than readiness and metrics requests.
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
)

func main() {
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
	if config.Mode == "broken" {
		os.Exit(3)
	}
	http.HandleFunc("/configs", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"mode":"rule"}`) })
	http.HandleFunc("/proxies", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"proxies":{}}`) })
	http.HandleFunc("/proxies/", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"delay":15}`) })
	http.HandleFunc("/connections", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"uploadTotal":100,"downloadTotal":200,"connections":[]}`)
	})
	if http.ListenAndServe(config.Experimental.API.Address, nil) != nil {
		os.Exit(4)
	}
}
