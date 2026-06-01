// Tiny healthcheck binary shipped in the api image.
// Exits 0 on HTTP 200 from the given URL, 1 otherwise.
//
//	healthcheck http://127.0.0.1:8080/healthz
package main

import (
	"net/http"
	"os"
	"time"
)

func main() {
	if len(os.Args) < 2 {
		os.Exit(2)
	}
	c := &http.Client{Timeout: 2 * time.Second}
	r, err := c.Get(os.Args[1])
	if err != nil {
		os.Exit(1)
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		os.Exit(1)
	}
}
