package nginx

import (
	"strings"
	"testing"
)

// allModules is a serving build that carries every compression module.
func allModules(rel string) bool {
	switch rel {
	case brotliFilterModule, brotliStaticModule, zstdFilterModule, zstdStaticModule:
		return true
	}
	return false
}

func renderHTTP(t *testing.T, s HTTPSettings) string {
	t.Helper()
	b, err := testPaths.RenderHTTPInclude(s)
	if err != nil {
		t.Fatalf("RenderHTTPInclude: %v", err)
	}
	return string(b)
}

func TestDefaultCompressionRendersTheSweetSpotLevels(t *testing.T) {
	out := renderHTTP(t, DefaultHTTPSettings())
	for _, want := range []string{
		"gzip_comp_level 5;", "brotli on;", "brotli_comp_level 4;", "brotli_static on;",
		"quic_retry off;", "quic_gso on;",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("default panel-http.conf lacks %q:\n%s", want, out)
		}
	}
	// zstd is off by default: its directives must not be rendered.
	if strings.Contains(out, "zstd") {
		t.Errorf("default panel-http.conf renders zstd while it is off:\n%s", out)
	}
}

func TestBrotliAndZstdListTextHTMLFirstAndGzipNot(t *testing.T) {
	s := DefaultHTTPSettings()
	s.Compression.Zstd = true
	s.Compression.Types = []string{"text/css", "text/html", "application/json"}
	out := renderHTTP(t, s)
	for _, want := range []string{
		"brotli_types text/html text/css application/json;",
		"zstd_types text/html text/css application/json;",
		"gzip_types text/css application/json;",
		"zstd_comp_level 3;", "zstd_static on;",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("panel-http.conf lacks %q:\n%s", want, out)
		}
	}
}

func TestStaticSwitchOffRendersNoPrecompressedDirectives(t *testing.T) {
	s := DefaultHTTPSettings()
	s.Compression.Static = false
	out := renderHTTP(t, s)
	for _, bad := range []string{"gzip_static", "brotli_static"} {
		if strings.Contains(out, bad) {
			t.Errorf("static off still renders %s:\n%s", bad, out)
		}
	}
}

func TestHTTP3OffRendersNoQUICTransportDirectives(t *testing.T) {
	s := DefaultHTTPSettings()
	s.HTTP3.Enabled = false
	out := renderHTTP(t, s)
	if strings.Contains(out, "quic_") {
		t.Errorf("HTTP/3 off still renders a quic_ directive:\n%s", out)
	}
	s.HTTP3.Enabled, s.HTTP3.Retry, s.HTTP3.GSO = true, true, false
	out = renderHTTP(t, s)
	if !strings.Contains(out, "quic_retry on;") || !strings.Contains(out, "quic_gso off;") {
		t.Errorf("retry on, gso off rendered wrong:\n%s", out)
	}
}

// quic_bpf routes packets to the right worker, so it only matters with more than
// one worker, and only while HTTP/3 is on.
func TestQUICBPFFollowsWorkersAndHTTP3(t *testing.T) {
	render := func(s HTTPSettings) string {
		b, err := testPaths.RenderMainInclude(s)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	s := DefaultHTTPSettings()
	if out := render(s); !strings.Contains(out, "quic_bpf on;") {
		t.Errorf("auto workers, HTTP/3 on: want quic_bpf on:\n%s", out)
	}
	s.WorkerProcesses = "1"
	if out := render(s); strings.Contains(out, "quic_bpf") {
		t.Errorf("one worker: quic_bpf not needed:\n%s", out)
	}
	s = DefaultHTTPSettings()
	s.HTTP3.Enabled = false
	if out := render(s); strings.Contains(out, "quic_bpf") {
		t.Errorf("HTTP/3 off: quic_bpf rendered:\n%s", out)
	}
	if out := render(DefaultHTTPSettings()); !strings.Contains(out, "include "+testPaths.ModulesConfPath()+";") {
		t.Errorf("panel-main.conf does not include modules.conf:\n%s", out)
	}
}

func TestTLSWithoutHTTP3HasNoQUICOrAltSvc(t *testing.T) {
	b, err := testPaths.RenderTLS("a.test", &TLS{
		CertFile: "/www/panel/ssl/sites/a.test/fullchain.pem", KeyFile: "/www/panel/ssl/sites/a.test/privkey.pem",
		HTTP3: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	out := string(b)
	for _, bad := range []string{"quic", "http3", "Alt-Svc"} {
		if strings.Contains(out, bad) {
			t.Errorf("tls.conf with HTTP/3 off still has %q:\n%s", bad, out)
		}
	}
	if !strings.Contains(out, "listen 443 ssl;") || !strings.Contains(out, "listen [::]:443 ssl;") {
		t.Errorf("HTTPS listeners went with HTTP/3:\n%s", out)
	}
}

func TestValidateCompression(t *testing.T) {
	cases := map[string]func(*HTTPSettings){
		"brotli level 12":    func(s *HTTPSettings) { s.Compression.BrotliLevel = 12 },
		"zstd level 0":       func(s *HTTPSettings) { s.Compression.ZstdLevel = 0 },
		"zstd level 20":      func(s *HTTPSettings) { s.Compression.ZstdLevel = 20 },
		"gzip level 10":      func(s *HTTPSettings) { s.Compression.GzipLevel = 10 },
		"no types":           func(s *HTTPSettings) { s.Compression.Types = nil },
		"too many types":     func(s *HTTPSettings) { s.Compression.Types = make([]string, maxCompressTypes+1) },
		"type injection":     func(s *HTTPSettings) { s.Compression.Types = []string{"text/css; if"} },
		"type with dollar":   func(s *HTTPSettings) { s.Compression.Types = []string{"text/$host"} },
		"type upper case":    func(s *HTTPSettings) { s.Compression.Types = []string{"Text/CSS"} },
		"type without slash": func(s *HTTPSettings) { s.Compression.Types = []string{"textcss"} },
	}
	for name, mut := range cases {
		s := DefaultHTTPSettings()
		mut(&s)
		if err := s.Validate(); err == nil {
			t.Errorf("%s: Validate accepted it", name)
		}
	}
	if err := DefaultHTTPSettings().Validate(); err != nil {
		t.Errorf("defaults rejected: %v", err)
	}
}

// A build without the modules renders no directive that needs them: the settings
// page keeps the choice, but nginx is never asked for a module it lacks.
func TestSettingsFilesDropCompressionTheBuildLacks(t *testing.T) {
	g := NewGlobal(nil, nil, nil, testPaths).WithCapabilitiesFrom(func(string) bool { return false })
	files, err := g.SettingsFiles(DefaultHTTPSettings())
	if err != nil {
		t.Fatal(err)
	}
	var http, mods string
	for _, f := range files {
		switch f.Path {
		case testPaths.HTTPIncludePath():
			http = string(f.Content)
		case testPaths.ModulesConfPath():
			mods = string(f.Content)
		}
	}
	if strings.Contains(http, "brotli on;") || strings.Contains(http, "brotli_static") {
		t.Errorf("an old build got brotli directives:\n%s", http)
	}
	if !strings.Contains(http, "gzip_comp_level 5;") {
		t.Errorf("gzip, which every build has, went missing:\n%s", http)
	}
	if strings.Contains(mods, "load_module") {
		t.Errorf("an old build's modules.conf loads modules:\n%s", mods)
	}
}

func TestSettingsFilesLoadTheModulesTheBuildHas(t *testing.T) {
	g := NewGlobal(nil, nil, nil, testPaths).WithCapabilitiesFrom(allModules)
	s := DefaultHTTPSettings()
	s.Compression.Zstd = true
	files, err := g.SettingsFiles(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if f.Path != testPaths.ModulesConfPath() {
			continue
		}
		got := string(f.Content)
		for _, want := range []string{brotliFilterModule, brotliStaticModule, zstdFilterModule, zstdStaticModule} {
			if !strings.Contains(got, "load_module "+want+";") {
				t.Errorf("modules.conf lacks %s:\n%s", want, got)
			}
		}
	}
}
