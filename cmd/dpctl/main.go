// Command dpctl is the CLI client for the deploypanel REST API.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

var version = "0.0.0-dev"

var usage = fmt.Sprintf(`dpctl %s

Usage:
  dpctl login [--email EMAIL] [--password PASSWORD]
  dpctl sites list [--team TEAM]
  dpctl sites create --team TEAM --slug SLUG --name NAME --type TYPE --spec SPEC
  dpctl sites delete --site SITE
  dpctl deploy --site SITE
  dpctl logs --site SITE [--follow]

Flags:
  --server SERVER   control plane address (default: http://127.0.0.1:8080)
  --token TOKEN     session cookie value (or use DP_SESSION_TOKEN env var)

(not all commands are fully implemented yet)
`, version)

func main() {
	server := flag.String("server", "http://127.0.0.1:8080", "control plane address")
	token := flag.String("token", "", "session token")
	flag.Parse()

	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}

	cmd := os.Args[1]

	switch cmd {
	case "login":
		cmdLogin(*server, *token, os.Args[2:])
	case "sites":
		cmdSites(*server, *token, os.Args[2:])
	case "deploy":
		cmdDeploy(*server, *token, os.Args[2:])
	case "logs":
		cmdLogs(*server, *token, os.Args[2:])
	default:
		fmt.Fprintf(os.Stderr, "dpctl: unknown command %q\n", cmd)
		os.Exit(2)
	}
}

func apiGet(server, token, path string) (int, []byte, error) {
	return apiRequest(server, token, "GET", path, nil)
}

func apiPost(server, token, path string, body interface{}) (int, []byte, error) {
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = strings.NewReader(string(b))
	}
	return apiRequest(server, token, "POST", path, r)
}

func apiRequest(server, token, method, path string, body io.Reader) (int, []byte, error) {
	req, err := http.NewRequest(method, server+path, body)
	if err != nil {
		return 0, nil, err
	}
	if token != "" {
		req.AddCookie(&http.Cookie{Name: "dp_session", Value: token})
	}
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, data, nil
}

func cmdLogin(server, token string, args []string) {
	email := flag.String("email", "", "user email")
	password := flag.String("password", "", "user password")
	flag.NewFlagSet("login", flag.ExitOnError)
	flag.Parse()

	if *email == "" {
		fmt.Fprint(os.Stderr, "email: ")
		var e string
		fmt.Scanln(&e)
		*email = e
	}
	if *password == "" {
		fmt.Fprint(os.Stderr, "password: ")
		var p string
		fmt.Scanln(&p)
		*password = p
	}

	body := map[string]string{"email": *email, "password": *password}
	status, data, err := apiPost(server, token, "/v1/auth/login", body)
	if err != nil {
		fmt.Fprintf(os.Stderr, "login failed: %v\n", err)
		os.Exit(1)
	}
	if status != http.StatusOK {
		fmt.Fprintf(os.Stderr, "login failed: %s\n", data)
		os.Exit(1)
	}
	fmt.Println("Login successful")
	_ = status
	_ = data
}

func cmdSites(server, token string, args []string) {
	subcmd := flag.String("subcmd", "", "list|create|delete")
	flag.NewFlagSet("sites", flag.ExitOnError)
	flag.Parse()

	switch *subcmd {
	case "list":
		cmdSitesList(server, token, flag.Args())
	case "create":
		cmdSitesCreate(server, token, flag.Args())
	case "delete":
		cmdSitesDelete(server, token, flag.Args())
	default:
		fmt.Fprintln(os.Stderr, "usage: dpctl sites list|create|delete")
		os.Exit(2)
	}
}

func cmdSitesList(server, token string, args []string) {
	team := flag.String("team", "", "filter by team ID")
	flag.NewFlagSet("list", flag.ExitOnError)
	flag.Parse()

	path := "/v1/sites"
	if *team != "" {
		path += "?team_id=" + *team
	}
	status, data, err := apiGet(server, token, path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "sites list failed: %v\n", err)
		os.Exit(1)
	}
	if status != http.StatusOK {
		fmt.Fprintf(os.Stderr, "sites list failed: %s\n", data)
		os.Exit(1)
	}
	fmt.Println(string(data))
}

func cmdSitesCreate(server, token string, args []string) {
	team := flag.String("team", "", "team ID (required)")
	slug := flag.String("slug", "", "site slug (required)")
	name := flag.String("name", "", "site name (required)")
	typ := flag.String("type", "container", "site type")
	spec := flag.String("spec", "{}", "site spec JSON")
	flag.NewFlagSet("create", flag.ExitOnError)
	flag.Parse()

	if *team == "" || *slug == "" || *name == "" {
		fmt.Fprintln(os.Stderr, "--team, --slug, and --name are required")
		os.Exit(2)
	}

	body := map[string]any{
		"team_id": *team,
		"slug":    *slug,
		"name":    *name,
		"type":    *typ,
		"spec":    json.RawMessage(*spec),
	}
	status, data, err := apiPost(server, token, "/v1/sites", body)
	if err != nil {
		fmt.Fprintf(os.Stderr, "sites create failed: %v\n", err)
		os.Exit(1)
	}
	if status != http.StatusCreated {
		fmt.Fprintf(os.Stderr, "sites create failed: %s\n", data)
		os.Exit(1)
	}
	fmt.Println(string(data))
}

func cmdSitesDelete(server, token string, args []string) {
	siteID := flag.String("site", "", "site ID (required)")
	flag.NewFlagSet("delete", flag.ExitOnError)
	flag.Parse()

	if *siteID == "" {
		fmt.Fprintln(os.Stderr, "--site is required")
		os.Exit(2)
	}
	req, err := http.NewRequest("DELETE", server+"/v1/sites/"+*siteID, nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "delete failed: %v\n", err)
		os.Exit(1)
	}
	if token != "" {
		req.AddCookie(&http.Cookie{Name: "dp_session", Value: token})
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "delete failed: %v\n", err)
		os.Exit(1)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		data, _ := io.ReadAll(resp.Body)
		fmt.Fprintf(os.Stderr, "delete failed: %s\n", data)
		os.Exit(1)
	}
	fmt.Println("Site deleted")
}

func cmdDeploy(server, token string, args []string) {
	siteID := flag.String("site", "", "site ID (required)")
	sourceKind := flag.String("source_kind", "image", "source kind")
	image := flag.String("image", "", "image reference (required)")
	flag.NewFlagSet("deploy", flag.ExitOnError)
	flag.Parse()

	if *siteID == "" || *image == "" {
		fmt.Fprintln(os.Stderr, "--site and --image are required")
		os.Exit(2)
	}

	body := map[string]any{
		"source_kind": *sourceKind,
		"image":       *image,
	}
	status, data, err := apiPost(server, token, "/v1/sites/"+*siteID+"/deployments", body)
	if err != nil {
		fmt.Fprintf(os.Stderr, "deploy failed: %v\n", err)
		os.Exit(1)
	}
	if status != http.StatusAccepted {
		fmt.Fprintf(os.Stderr, "deploy failed: %s\n", data)
		os.Exit(1)
	}
	fmt.Println(string(data))
}

func cmdLogs(server, token string, args []string) {
	siteID := flag.String("site", "", "site ID (required)")
	follow := flag.Bool("follow", true, "follow log stream")
	flag.NewFlagSet("logs", flag.ExitOnError)
	flag.Parse()

	if *siteID == "" {
		fmt.Fprintln(os.Stderr, "--site is required")
		os.Exit(2)
	}
	path := fmt.Sprintf("/v1/sites/%s/logs?follow=%t", *siteID, *follow)
	status, data, err := apiGet(server, token, path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "logs failed: %v\n", err)
		os.Exit(1)
	}
	if status != http.StatusOK {
		fmt.Fprintf(os.Stderr, "logs failed: %s\n", data)
		os.Exit(1)
	}
	fmt.Print(string(data))
}
