package pups

// The stand-alone server: config.json, HTTPS with certificates from Let's Encrypt (ACME) or from files, the
// redirect from HTTP, and a graceful shutdown.

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/crypto/acme"
	"golang.org/x/crypto/acme/autocert"
)

// ServerConfig are the settings of the server itself, also in config.json.
type ServerConfig struct {
	// TLS: "acme" (certificates from Let's Encrypt, the default for an https origin), "files" (TLSCertFile and
	// TLSKeyFile) or "off" (plain HTTP, behind a reverse proxy that terminates TLS, or for local tests).
	TLS         string
	TLSCertFile string
	TLSKeyFile  string
	// ACMEEmail is the contact for the certificate authority (optional); ACMEDirectory its directory URL (default:
	// Let's Encrypt).
	ACMEEmail     string
	ACMEDirectory string
	// Listen is the address of the HTTPS server (or of the HTTP server with TLS off).
	Listen string
	// HTTPListen is the address of the HTTP server that redirects to HTTPS and answers ACME's HTTP challenges; ""
	// for none.
	HTTPListen string
}

// LoadConfig reads config.json (and data/detected.json). Relative paths in it are relative to its folder.
func LoadConfig(file string) (*Config, *ServerConfig, error) {
	text, err := os.ReadFile(file)
	if err != nil {
		return nil, nil, fmt.Errorf("cannot read %s: %w. Copy config.example.json to config.json and fill it in (see README.md)", file, err)
	}
	var raw map[string]any
	d := json.NewDecoder(strings.NewReader(string(text)))
	d.UseNumber()
	if err := d.Decode(&raw); err != nil {
		return nil, nil, fmt.Errorf("%s is not a JSON object: %w", file, err)
	}
	dir, _ := filepath.Abs(filepath.Dir(file))
	resolve := func(key, def string) {
		v, _ := raw[key].(string)
		if v == "" {
			v = def
		}
		if v != "" && !filepath.IsAbs(v) {
			v = filepath.Join(dir, v)
		}
		if v != "" {
			raw[key] = v
		}
	}
	resolve("data_dir", "data")
	resolve("site_dir", filepath.Join(raw["data_dir"].(string), "site"))
	resolve("extra_ca", "")
	resolve("tls_cert_file", "")
	resolve("tls_key_file", "")
	var detected map[string]any
	if b, err := os.ReadFile(raw["data_dir"].(string) + "/detected.json"); err == nil {
		json.Unmarshal(b, &detected)
	}
	cfg, err := mustConfig(raw, detected, "")
	if err != nil {
		return nil, nil, err
	}
	s := &ServerConfig{}
	for key, p := range map[string]*string{"tls": &s.TLS, "tls_cert_file": &s.TLSCertFile, "tls_key_file": &s.TLSKeyFile, "acme_email": &s.ACMEEmail,
		"acme_directory": &s.ACMEDirectory, "listen": &s.Listen} {
		if v, ok := raw[key]; ok {
			if *p, ok = v.(string); !ok {
				return nil, nil, fmt.Errorf("'%s' must be a string", key)
			}
		}
	}
	if s.TLS == "" {
		s.TLS = "acme"
		if !strings.HasPrefix(cfg.Origin, "https:") {
			s.TLS = "off"
		}
	}
	switch s.TLS {
	case "acme", "files":
		if s.Listen == "" {
			s.Listen = ":443"
		}
		s.HTTPListen = ":80"
	case "off":
		if s.Listen == "" {
			s.Listen = ":8080"
		}
	default:
		return nil, nil, fmt.Errorf("'tls' must be \"acme\", \"files\" or \"off\"")
	}
	if v, ok := raw["http_listen"]; ok {
		if s.HTTPListen, ok = v.(string); !ok {
			return nil, nil, fmt.Errorf("'http_listen' must be a string")
		}
	}
	cfg.TLSMode = s.TLS
	if s.TLS == "files" && (s.TLSCertFile == "" || s.TLSKeyFile == "") {
		return nil, nil, fmt.Errorf("with \"tls\": \"files\", set 'tls_cert_file' and 'tls_key_file'")
	}
	if s.TLS == "acme" && (net.ParseIP(cfg.RpId) != nil || !strings.Contains(cfg.RpId, ".")) {
		return nil, nil, fmt.Errorf("certificates from Let's Encrypt need a public domain name, not %s: set \"tls\" to \"files\" or \"off\"", cfg.RpId)
	}
	return cfg, s, nil
}

// Serve runs the server until SIGINT or SIGTERM.
func Serve(cfg *Config, s *ServerConfig) error {
	Log.File = logFile(cfg.DataDir)
	var ctx *Ctx
	if e := try[error](func() { ctx = NewCtx(cfg, nil, nil, nil) }); e != nil {
		return e
	}
	handler := &Handler{Ctx: ctx}
	main := &http.Server{
		Addr: s.Listen, Handler: handler,
		ReadHeaderTimeout: 20 * time.Second,
		// Large uploads and downloads on slow connections.
		ReadTimeout: 5 * time.Minute, WriteTimeout: 10 * time.Minute, IdleTimeout: 2 * time.Minute,
		MaxHeaderBytes: 64 << 10,
	}
	var redirect *http.Server
	toHTTPS := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" && r.Method != "HEAD" {
			http.Error(w, "Use HTTPS", http.StatusBadRequest)
			return
		}
		http.Redirect(w, r, cfg.Origin+r.URL.RequestURI(), http.StatusMovedPermanently)
	})
	switch s.TLS {
	case "acme":
		m := &autocert.Manager{
			Prompt: autocert.AcceptTOS, Cache: autocert.DirCache(cfg.DataDir + "/acme"),
			HostPolicy: autocert.HostWhitelist(cfg.RpId), Email: s.ACMEEmail,
		}
		if s.ACMEDirectory != "" {
			m.Client = &acme.Client{DirectoryURL: s.ACMEDirectory}
		}
		main.TLSConfig = m.TLSConfig()
		main.TLSConfig.MinVersion = tls.VersionTLS12
		if s.HTTPListen != "" {
			redirect = &http.Server{Addr: s.HTTPListen, Handler: m.HTTPHandler(toHTTPS), ReadHeaderTimeout: 20 * time.Second}
		}
	case "files":
		cert, err := tls.LoadX509KeyPair(s.TLSCertFile, s.TLSKeyFile)
		if err != nil {
			return fmt.Errorf("cannot load the certificate: %w", err)
		}
		// Read again when the files change (e.g. renewed by certbot), at most once a minute.
		main.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: certReloader(s.TLSCertFile, s.TLSKeyFile, &cert)}
		if s.HTTPListen != "" {
			redirect = &http.Server{Addr: s.HTTPListen, Handler: toHTTPS, ReadHeaderTimeout: 20 * time.Second}
		}
	}
	errs := make(chan error, 2)
	go func() {
		Log.Event("server.start", "origin", cfg.Origin, "listen", s.Listen, "tls", s.TLS, "version", VERSION)
		if s.TLS == "off" {
			errs <- main.ListenAndServe()
		} else {
			errs <- main.ListenAndServeTLS("", "")
		}
	}()
	if redirect != nil {
		go func() { errs <- redirect.ListenAndServe() }()
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	select {
	case err := <-errs:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case sig := <-stop:
		Log.Event("server.stop", "signal", sig.String())
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if redirect != nil {
		redirect.Shutdown(shutdown)
	}
	return main.Shutdown(shutdown)
}

func certReloader(certFile, keyFile string, initial *tls.Certificate) func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	cert := initial
	var mu sync.Mutex
	var checked time.Time
	var mtime time.Time
	if st, err := os.Stat(certFile); err == nil {
		mtime = st.ModTime()
	}
	return func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
		mu.Lock()
		defer mu.Unlock()
		if time.Since(checked) > time.Minute {
			checked = time.Now()
			if st, err := os.Stat(certFile); err == nil && st.ModTime().After(mtime) {
				if c, err := tls.LoadX509KeyPair(certFile, keyFile); err == nil {
					cert, mtime = &c, st.ModTime()
				}
			}
		}
		return cert, nil
	}
}
