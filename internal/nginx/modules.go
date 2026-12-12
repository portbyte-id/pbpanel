package nginx

import (
	"bytes"
	"path"
)

// The compression modules a build carries, as `load_module` takes them: relative
// to the build's prefix, like the ModSecurity and attachment modules. Every build
// made from the current recipe ships all four; a build made before has none, and
// the Nginx page says a newer build is needed.
const (
	brotliFilterModule = "modules/ngx_http_brotli_filter_module.so"
	brotliStaticModule = "modules/ngx_http_brotli_static_module.so"
	zstdFilterModule   = "modules/ngx_http_zstd_filter_module.so"
	zstdStaticModule   = "modules/ngx_http_zstd_static_module.so"
)

// Capabilities says which compression algorithms the serving build can run.
type Capabilities struct {
	Brotli bool
	Zstd   bool
}

// CapabilitiesOf reads the module files out of a build's prefix. has reports
// whether a path relative to that prefix exists.
func CapabilitiesOf(has func(rel string) bool) Capabilities {
	return Capabilities{
		Brotli: has(brotliFilterModule) && has(brotliStaticModule),
		Zstd:   has(zstdFilterModule) && has(zstdStaticModule),
	}
}

// Effective is what the build can actually do with the settings asked for: an
// algorithm the settings turn on but the build lacks is off, so its directives are
// not rendered and nginx -t never sees a directive without its module.
func (c Capabilities) Effective(brotli, zstd bool) (bool, bool) {
	return brotli && c.Brotli, zstd && c.Zstd
}

// ModulesConfPath is the file of `load_module` lines that panel-main.conf includes.
// It is main context, which is where load_module has to be.
func (p Paths) ModulesConfPath() string { return path.Join(p.Dir(), "modules.conf") }

// RenderModulesConf renders modules.conf for the algorithms that are on. Brotli
// loads before zstd on purpose. nginx runs its body filters in the reverse of
// load order, and gzip is compiled in, so with this order zstd is tried first,
// then brotli, then gzip; a client that accepts several gets the best of them.
// The order is not yet confirmed by a live request.
func RenderModulesConf(brotli, zstd bool) []byte {
	var b bytes.Buffer
	b.WriteString("# Managed by PB panel (compression modules). Rewritten on every save of the Nginx settings.\n")
	if brotli {
		b.WriteString("load_module " + brotliFilterModule + ";\n")
		b.WriteString("load_module " + brotliStaticModule + ";\n")
	}
	if zstd {
		b.WriteString("load_module " + zstdFilterModule + ";\n")
		b.WriteString("load_module " + zstdStaticModule + ";\n")
	}
	return b.Bytes()
}
