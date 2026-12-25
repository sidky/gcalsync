package main

import (
	"context"
	"log"
	"net/http"
	"os"
)

func main() {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	if mode := os.Getenv("GCAL_LOCAL"); mode != "" {
		a, e := localApp(context.Background(), mode, port)
		if e != nil {
			log.Fatal(e)
		}
		log.Printf("Local %s mode at %s", mode, a.origin)
		log.Fatal(http.ListenAndServe("127.0.0.1:"+port, a.localHandler(a.handler())))
	}
	log.Fatal(http.ListenAndServe(":"+port, routes()))
}
