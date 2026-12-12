package nginx

import (
	"strings"
	"testing"
)

func TestRenderModulesConfLoadsOnlyWhatIsOn(t *testing.T) {
	off := string(RenderModulesConf(false, false))
	if strings.Contains(off, "load_module") {
		t.Errorf("both off: modules.conf loads something:\n%s", off)
	}
	br := string(RenderModulesConf(true, false))
	if !strings.Contains(br, "load_module "+brotliFilterModule+";") || !strings.Contains(br, "load_module "+brotliStaticModule+";") || strings.Contains(br, "zstd") {
		t.Errorf("brotli only:\n%s", br)
	}
}

// nginx runs body filters in the reverse of load order, so brotli has to load
// before zstd for zstd to be tried first.
func TestRenderModulesConfLoadsBrotliBeforeZstd(t *testing.T) {
	both := string(RenderModulesConf(true, true))
	if strings.Index(both, brotliFilterModule) > strings.Index(both, zstdFilterModule) {
		t.Errorf("zstd is loaded before brotli:\n%s", both)
	}
}

func TestCapabilitiesOfNeedsBothModulesOfAnAlgorithm(t *testing.T) {
	has := func(files ...string) func(string) bool {
		set := map[string]bool{}
		for _, f := range files {
			set[f] = true
		}
		return func(rel string) bool { return set[rel] }
	}
	if c := CapabilitiesOf(has()); c.Brotli || c.Zstd {
		t.Errorf("no files: %+v", c)
	}
	// A filter without its static module is not enough: the static directive would fail.
	if c := CapabilitiesOf(has(brotliFilterModule)); c.Brotli {
		t.Errorf("filter only: brotli reported")
	}
	c := CapabilitiesOf(has(brotliFilterModule, brotliStaticModule, zstdFilterModule, zstdStaticModule))
	if !c.Brotli || !c.Zstd {
		t.Errorf("all four: %+v", c)
	}
}

// An older build without the modules turns the algorithms off rather than
// rendering directives nginx would refuse.
func TestEffectiveDropsWhatTheBuildLacks(t *testing.T) {
	c := Capabilities{Brotli: true, Zstd: false}
	br, zs := c.Effective(true, true)
	if !br || zs {
		t.Errorf("Effective(true,true) on a brotli-only build = %v,%v; want true,false", br, zs)
	}
	br, zs = Capabilities{}.Effective(true, true)
	if br || zs {
		t.Errorf("Effective on a build with no modules = %v,%v; want false,false", br, zs)
	}
}

func TestModulesConfPathIsInTheNginxDir(t *testing.T) {
	if got := testPaths.ModulesConfPath(); !strings.HasSuffix(got, "/panel/nginx/modules.conf") {
		t.Errorf("ModulesConfPath = %q", got)
	}
}
