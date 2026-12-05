// xvserver: private server for Dragon Ball Xenoverse (PC).
//
//	xvserver serve   -config xvserver.json
//	xvserver admin-password -config xvserver.json
//
// The game is sent to the server by xvredirect (see the xvredirect folder),
// built and shipped apart from the server: the server never changes the game.
package main

import (
	"flag"
	"fmt"
	"os"

	"xvserver/internal/admin"
)

func usage() {
	fmt.Fprintf(os.Stderr, `xvserver - private server for Dragon Ball Xenoverse (PC)

Commands:
  serve    Run the server (HTTPS API + online Hall servers)
  admin-password  Make a new password for the admin page (xvserv-admin)

Run "xvserver <command> -h" for the options of a command.
`)
	os.Exit(2)
}

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	cmd, args := os.Args[1], os.Args[2:]
	var err error
	switch cmd {
	case "serve":
		err = cmdServe(args)
	case "admin-password":
		err = cmdAdminPassword(args)
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// cmdAdminPassword makes a new password for the admin page. A running
// server uses it at once and closes the open admin sessions.
func cmdAdminPassword(args []string) error {
	fs := flag.NewFlagSet("admin-password", flag.ExitOnError)
	cfgPath := fs.String("config", "xvserver.json", "configuration file")
	fs.Parse(args)
	cfg, err := loadConfig(*cfgPath, false)
	if err != nil {
		return err
	}
	if cfg.AdminPasswordFile == "" {
		return fmt.Errorf("%s: admin_password_file is empty", *cfgPath)
	}
	pw, err := admin.ResetPassword(cfg.AdminPasswordFile)
	if err != nil {
		return err
	}
	fmt.Printf("New admin password: %s\n(its hash is in %s; open admin sessions are closed)\n", pw, cfg.AdminPasswordFile)
	return nil
}
