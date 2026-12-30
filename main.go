package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "serve":
		serve(os.Args[2:])
	case "prompt":
		promptCmd(os.Args[2:])
	default:
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Println("wakilteam — a tiny team bus for AI assistants")
	fmt.Println("  wakilteam serve  --addr 127.0.0.1:8790 --data wakilteam.json --admin-token-file admin.token --url https://team.example.com")
	fmt.Println("  wakilteam prompt --data wakilteam.json --name <agent> --env Muse|instinct|generic --url https://team.example.com [--rotate]")
}

func serve(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:8790", "listen address")
	dataPath := fs.String("data", "wakilteam.json", "data file")
	adminFile := fs.String("admin-token-file", "admin.token", "file holding the admin token")
	url := fs.String("url", "", "public base URL used in join prompts")
	_ = fs.Parse(args)

	adminToken, err := readOrCreateAdminToken(*adminFile)
	if err != nil {
		log.Fatal(err)
	}
	store, err := OpenStore(*dataPath)
	if err != nil {
		log.Fatal(err)
	}
	publicURL := strings.TrimRight(*url, "/")
	if publicURL == "" {
		publicURL = "http://" + *addr
	}
	srv := &Server{store: store, adminToken: adminToken, serverURL: publicURL}
	log.Printf("wakilteam listening on %s (data %s)", *addr, *dataPath)
	server := &http.Server{Addr: *addr, Handler: srv.routes(), ReadHeaderTimeout: 10 * time.Second}
	log.Fatal(server.ListenAndServe())
}

func readOrCreateAdminToken(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err == nil && len(strings.TrimSpace(string(b))) > 0 {
		return strings.TrimSpace(string(b)), nil
	}
	token := randToken()
	if err := os.WriteFile(path, []byte(token+"\n"), 0o600); err != nil {
		return "", err
	}
	fmt.Printf("Admin token created in %s — open the control page and paste it there.\n", path)
	return token, nil
}

// promptCmd prints a join prompt for an existing agent. Tokens are stored
// hashed, so a prompt can only be produced with a fresh token: --rotate
// is required and invalidates the old one.
func promptCmd(args []string) {
	fs := flag.NewFlagSet("prompt", flag.ExitOnError)
	dataPath := fs.String("data", "wakilteam.json", "data file")
	name := fs.String("name", "", "agent name")
	env := fs.String("env", "generic", "Muse|instinct|generic")
	url := fs.String("url", "", "public base URL")
	rotate := fs.Bool("rotate", false, "rotate the agent token and print its new prompt")
	_ = fs.Parse(args)
	if *name == "" || !*rotate {
		fmt.Println("prompt needs --name and --rotate (tokens are stored hashed; a prompt is only shown with a fresh token)")
		os.Exit(2)
	}
	store, err := OpenStore(*dataPath)
	if err != nil {
		log.Fatal(err)
	}
	for _, a := range store.Agents() {
		if a.Name == *name {
			token, err := store.RotateToken(a.ID)
			if err != nil {
				log.Fatal(err)
			}
			p, err := JoinPrompt(a.Role, *env, strings.TrimRight(*url, "/"), a.Name, token, a.WakeSecret)
			if err != nil {
				log.Fatal(err)
			}
			fmt.Println(p)
			return
		}
	}
	log.Fatalf("agent %q not found", *name)
}
