package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"os"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/overview"
	"git.subcult.tv/subculture-collective/mantik/internal/web"
)

const defaultWebURL = "http://127.0.0.1:40881"

// runWeb serves the browser app (`mantik web`) or prints a sign-in link for it
// (`mantik web link`).
func runWeb(ctx context.Context, args []string, out, errOut io.Writer) error {
	if len(args) > 0 && args[0] == "link" {
		return runWebLink(args[1:], out, errOut)
	}
	fs := flag.NewFlagSet("web", flag.ContinueOnError)
	fs.SetOutput(errOut)
	addr := fs.String("addr", "127.0.0.1:40881", "address to listen on")
	allowRemote := fs.Bool("allow-remote", false, "allow a non-loopback listen address")
	base := fs.String("api-url", defaultURL, "service HTTP origin")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected web arguments")
	}
	if err := web.CheckListenAddress(*addr, *allowRemote); err != nil {
		return err
	}
	service, err := url.Parse(*base)
	if err != nil || service.Scheme != "http" || service.Host == "" || service.User != nil || service.RawQuery != "" || service.Fragment != "" || service.Path != "" && service.Path != "/" {
		return errors.New("api-url must be an HTTP origin without credentials or a path")
	}
	dir, err := mantikStateDir()
	if err != nil {
		return err
	}
	secret, err := web.LoadSecret(dir)
	if err != nil {
		return err
	}
	log := slog.New(slog.NewTextHandler(errOut, nil))
	token := serviceToken(*base)
	if token == "" {
		log.Warn("no service token found; forwarding without one", "api_url", *base)
	}
	server, err := web.New(web.Config{Service: service, Token: token, Secret: secret, Log: log, Host: overview.Host{Services: hostServices(), StateDir: dir, CollectorSettings: collectorEnvFile()}})
	if err != nil {
		return err
	}
	l, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	log.Info("mantik web listening", "url", "http://"+l.Addr().String(), "service", *base)
	return web.Serve(ctx, l, server, log)
}

func runWebLink(args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("web link", flag.ContinueOnError)
	fs.SetOutput(errOut)
	base := fs.String("url", envOr("MANTIK_WEB_URL", defaultWebURL), "the web app's address as the browser reaches it (or env MANTIK_WEB_URL)")
	life := fs.Duration("for", web.DefaultLinkLife, fmt.Sprintf("how long the link stays usable, at most %s", web.MaxLinkLife))
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected web link arguments")
	}
	u, err := url.Parse(*base)
	if err != nil {
		return errors.New("url must be an HTTP or HTTPS origin")
	}
	dir, err := mantikStateDir()
	if err != nil {
		return err
	}
	secret, err := web.LoadSecret(dir)
	if err != nil {
		return err
	}
	link, err := web.SignInLink(u, secret, time.Now(), *life)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, link)
	return err
}

func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}
