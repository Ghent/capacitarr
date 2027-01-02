// Command testlab runs a testlab scenario against a real Capacitarr container.
// scripts/testlab uses it; it is not part of the released app.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"capacitarr/internal/testlab"
	"capacitarr/internal/testlab/apishape"
)

const usage = `Usage: testlab <command> [flags]

Commands:
  serve      Serve a scenario's fake services, and relay Capacitarr's web UI
  seed       Set up a new Capacitarr to use a scenario
  scenarios  List the scenarios
  record     Save which fields a real app sends, with GET requests only

Run "testlab <command> -h" for a command's flags.
`

func main() {
	log.SetFlags(log.Ltime)
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1], os.Args[2:]); err != nil {
		log.Print("Error: ", err)
		stop()
		os.Exit(1) //nolint:gocritic // stop was called above
	}
}

func run(ctx context.Context, command string, args []string) error {
	flags := flag.NewFlagSet(command, flag.ExitOnError)
	name := flags.String("scenario", testlab.Scenarios()[0].Name, "scenario to use")
	app := flags.String("app", "http://app:2187", "Capacitarr's URL")

	switch command {
	case "record":
		kind := flags.String("type", "", "app to record: "+strings.Join(apishape.Apps(), ", "))
		_ = flags.Parse(args) // Exits on an error
		return record(ctx, *kind)
	case "serve":
		addr := flags.String("listen", ":8080", "address of the fake services")
		uiAddr := flags.String("ui", ":2187", "address that relays Capacitarr's web UI")
		delay := flags.Duration("delete-delay", time.Second, "how long it takes to delete each file")
		_ = flags.Parse(args) // Exits on an error
		return serve(ctx, *name, *addr, *uiAddr, *app, *delay)
	case "seed":
		services := flags.String("services", "http://lab:8080", "URL of the fake services, as Capacitarr reaches them")
		mode := flags.String("mode", "approval", "mode of every disk group: dry-run, approval, auto, or sunset")
		_ = flags.Parse(args) // Exits on an error
		scenario, err := testlab.FindScenario(*name)
		if err != nil {
			return err
		}
		return seed(ctx, *app, *services, *mode, scenario)
	case "scenarios":
		for _, s := range testlab.Scenarios() {
			fmt.Printf("%-16s %s\n", s.Name, s.Summary)
		}
		return nil
	default:
		return fmt.Errorf("unknown command %q", command)
	}
}

// record writes the recording of a real app to the standard output. Its address and key
// come from the environment, so that they do not show up in the list of processes.
func record(ctx context.Context, app string) error {
	recording, err := apishape.Record(ctx, app, os.Getenv("RECORD_URL"), os.Getenv("RECORD_KEY"))
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(recording)
}

// serve runs until the context ends. It relays the web UI because Capacitarr's own
// container is on a network without a route out, so it cannot publish a port.
func serve(ctx context.Context, name, addr, uiAddr, app string, deleteDelay time.Duration) error {
	scenario, err := testlab.FindScenario(name)
	if err != nil {
		return err
	}
	appURL, err := url.Parse(app)
	if err != nil {
		return err
	}
	lab := scenario.Build()
	lab.Observe(func(r testlab.Request) {
		if testlab.Changes(r) || r.Status != http.StatusOK {
			log.Printf("%s: %s %s %s -> %d", r.Service, r.Method, r.URI, r.Body, r.Status)
		}
	})
	lab.BeforeDelete(func(string) error { time.Sleep(deleteDelay); return nil })
	relay := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(appURL)
		r.Out.Host = r.In.Host
	}}

	servers := []*http.Server{
		{Addr: addr, Handler: lab, ReadHeaderTimeout: 10 * time.Second},
		{Addr: uiAddr, Handler: relay, ReadHeaderTimeout: 10 * time.Second},
	}
	failed := make(chan error, len(servers))
	for _, s := range servers {
		go func() { failed <- s.ListenAndServe() }()
		defer func() { _ = s.Close() }()
	}
	log.Printf("Serving scenario %s. Deletions and failed requests are listed below.", scenario.Name)

	select {
	case <-ctx.Done():
		return nil
	case err := <-failed:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}
