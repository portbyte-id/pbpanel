package php

import (
	"strings"
	"testing"
)

// isolatedPool renders the pool of a site that runs as its own user.
func isolatedPool(t *testing.T, hardened bool) string {
	t.Helper()
	p := testPaths
	b, err := p.RenderPool(Pool{
		Name: "a_test", Domain: "a.test", Version: "8.3", Root: "/www/services/sites/a.test",
		Settings: DefaultPoolSettings(),
		Isolation: Isolation{
			User:     "s_a_test",
			DataDir:  p.SiteDataDir("a.test"),
			Hardened: hardened,
		},
	})
	if err != nil {
		t.Fatalf("RenderPool: %v", err)
	}
	return string(b)
}

func TestSharedPoolRunsAsWWWAndHasNoIsolationLines(t *testing.T) {
	b, err := testPaths.RenderPool(Pool{
		Name: "a_test", Domain: "a.test", Version: "8.3", Root: "/www/services/sites/a.test",
		Settings: DefaultPoolSettings(),
	})
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{
		"user = www\n", "group = www\n", "listen.owner = www\n", "listen.group = www\n",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("shared pool lacks %q:\n%s", want, s)
		}
	}
	for _, not := range []string{"open_basedir", "session.save_path", "disable_functions", "TMPDIR", "s_a_test"} {
		if strings.Contains(s, not) {
			t.Errorf("shared pool must not carry %q; it renders as before isolation existed:\n%s", not, s)
		}
	}
}

func TestIsolatedPoolRunsAsItsSiteUserAndListensForWWW(t *testing.T) {
	s := isolatedPool(t, false)
	for _, want := range []string{
		"user = s_a_test\n",
		"group = s_a_test\n",
		"listen.owner = s_a_test\n",
		"listen.group = www\n",
		"php_admin_value[open_basedir] = /www/services/sites/a.test:/www/services/site-data/a.test/tmp:/www/services/site-data/a.test/sessions:/www/services/site-data/a.test/uploads\n",
		"php_admin_value[sys_temp_dir] = /www/services/site-data/a.test/tmp\n",
		"php_admin_value[upload_tmp_dir] = /www/services/site-data/a.test/uploads\n",
		"php_admin_value[session.save_path] = /www/services/site-data/a.test/sessions\n",
		"env[TMPDIR] = /www/services/site-data/a.test/tmp\n",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("isolated pool lacks %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "disable_functions") {
		t.Errorf("an unhardened site must keep the functions enabled:\n%s", s)
	}
}

func TestHardenedPoolDisablesTheFunctionsThatRunCommands(t *testing.T) {
	s := isolatedPool(t, true)
	want := "php_admin_value[disable_functions] = " + HardenedDisabledFunctions + "\n"
	if !strings.Contains(s, want) {
		t.Fatalf("hardened pool lacks %q:\n%s", want, s)
	}
	for _, fn := range []string{"exec", "shell_exec", "system", "proc_open", "popen"} {
		if !strings.Contains(HardenedDisabledFunctions, fn) {
			t.Errorf("the hardened preset does not disable %s", fn)
		}
	}
}

func TestPoolRefusesADataDirectoryOutsideTheSiteDataRoot(t *testing.T) {
	_, err := testPaths.RenderPool(Pool{
		Name: "a_test", Domain: "a.test", Version: "8.3", Root: "/www/services/sites/a.test",
		Settings:  DefaultPoolSettings(),
		Isolation: Isolation{User: "s_a_test", DataDir: "/www/services/sites/a.test/data"},
	})
	if err == nil {
		t.Fatal("a data directory inside the web root was accepted")
	}
}

func TestPoolRefusesAUserThatIsNotASiteUser(t *testing.T) {
	_, err := testPaths.RenderPool(Pool{
		Name: "a_test", Domain: "a.test", Version: "8.3", Root: "/www/services/sites/a.test",
		Settings:  DefaultPoolSettings(),
		Isolation: Isolation{User: "root", DataDir: testPaths.SiteDataDir("a.test")},
	})
	if err == nil {
		t.Fatal("a pool was rendered for a user that is not a site user")
	}
}

func TestUnitIsolatesProcessesAndListsTheSiteDataRoot(t *testing.T) {
	u := UnitText(testPaths, "8.3")
	if !strings.Contains(u, "ProtectProc=invisible\n") {
		t.Errorf("the unit does not hide other users' processes:\n%s", u)
	}
	var rw string
	for _, line := range strings.Split(u, "\n") {
		if strings.HasPrefix(line, "ReadWritePaths=") {
			rw = line
		}
	}
	if !strings.Contains(rw, testPaths.SiteDataRoot()) {
		t.Errorf("ReadWritePaths lacks the site data root: %q", rw)
	}
	if !strings.Contains(u, "ProtectHome=read-only\n") {
		t.Error("ProtectHome must stay read-only (step 0 measured that true hides /home roots)")
	}
}
