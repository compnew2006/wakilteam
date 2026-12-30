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
	case "reset-admin":
		resetAdminCmd(os.Args[2:])
	default:
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Println("wakilteam — a tiny team bus for AI assistants")
	fmt.Println("  wakilteam serve  --addr 127.0.0.1:8790 --data wakilteam.json --url https://team.example.com")
	fmt.Println("  wakilteam reset-admin --data wakilteam.json   (forgotten admin password; stop the service first)")
	fmt.Println("  wakilteam prompt --data wakilteam.json --name <agent> --env Muse|instinct|hyv|generic --url https://team.example.com [--rotate]")
}

func serve(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:8790", "listen address")
	dataPath := fs.String("data", "wakilteam.json", "data file")
	_ = fs.String("admin-token-file", "", "deprecated and ignored: the owner sets the admin password on first visit")
	url := fs.String("url", "", "public base URL used in join prompts")
	_ = fs.Parse(args)

	store, err := OpenStore(*dataPath)
	if err != nil {
		log.Fatal(err)
	}
	publicURL := strings.TrimRight(*url, "/")
	if publicURL == "" {
		publicURL = "http://" + *addr
	}
	if code, err := store.EnsureSetupCode(); err != nil {
		log.Fatal(err)
	} else if code != "" {
		codePath := *dataPath + ".setup-code"
		if err := os.WriteFile(codePath, []byte(code+"\n"), 0o600); err != nil {
			log.Fatal(err)
		}
		log.Printf("team data exists but no admin password is set: one-time setup code written to %s", codePath)
	}
	srv := &Server{store: store, serverURL: publicURL, claimLimiter: newIPLimiter(20, time.Minute)}
	log.Printf("wakilteam listening on %s (data %s)", *addr, *dataPath)
	server := &http.Server{Addr: *addr, Handler: srv.routes(), ReadHeaderTimeout: 10 * time.Second}
	log.Fatal(server.ListenAndServe())
}

// promptCmd prints a join prompt for an existing agent. Tokens are stored
// hashed, so a prompt can only be produced with a fresh token: --rotate
// is required and invalidates the old one.
func promptCmd(args []string) {
	fs := flag.NewFlagSet("prompt", flag.ExitOnError)
	dataPath := fs.String("data", "wakilteam.json", "data file")
	name := fs.String("name", "", "agent name")
	env := fs.String("env", "generic", "Muse|instinct|hyv|generic")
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
			code, err := store.RotateTokenEnv(a.ID, *env)
			if err != nil {
				log.Fatal(err)
			}
			p, err := JoinPrompt(a.Role, *env, strings.TrimRight(*url, "/"), a.Name, code)
			if err != nil {
				log.Fatal(err)
			}
			fmt.Println(p)
			return
		}
	}
	log.Fatalf("agent %q not found", *name)
}

// resetAdminCmd clears the admin password hash so the next visit to the
// control page asks the owner to choose a new one. Server access only;
// there is no web reset and no back door. Stop the service first so the
// running process does not overwrite the data file.
func resetAdminCmd(args []string) {
	fs := flag.NewFlagSet("reset-admin", flag.ExitOnError)
	dataPath := fs.String("data", "wakilteam.json", "data file")
	_ = fs.Parse(args)
	if _, err := os.Stat(*dataPath); err != nil {
		log.Fatalf("data file not found: %s", *dataPath)
	}
	store, err := OpenStore(*dataPath)
	if err != nil {
		log.Fatal(err)
	}
	if err := store.ClearAdminPassword(); err != nil {
		log.Fatal(err)
	}
	if len(store.Agents()) > 0 {
		code, err := store.NewSetupCode()
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println("Admin password cleared. Start the service, open the control page,")
		fmt.Println("choose a new password, and enter this one-time setup code:")
		fmt.Println(code)
		return
	}
	fmt.Println("Admin password cleared. Start the service and open the control page to choose a new one.")
}
