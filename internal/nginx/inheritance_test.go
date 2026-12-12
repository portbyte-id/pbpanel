package nginx

import (
	"strings"
	"testing"
)

func TestInheritanceWarningsFlagsOwnAddHeader(t *testing.T) {
	site := `server {
    # >>> pb:headers
    add_header X-Test "1" always;
    # <<< pb:headers

    add_header Server-Level "1" always;

    location /app {
        add_header X-Own "1";
        proxy_pass http://127.0.0.1:3000;
    }

    location /plain {
        try_files $uri =404;
    }
}
`
	got := InheritanceWarnings([]byte(site))
	if len(got) != 1 || !strings.Contains(got[0], "location /app") {
		t.Fatalf("want one warning for /app, got %v", got)
	}
}

func TestInheritanceWarningsIgnoresServerLevelAndPanelBlocks(t *testing.T) {
	site := "server {\n    # >>> pb:headers\n    add_header X-A \"1\" always;\n    # <<< pb:headers\n    location / {\n        root /www;\n    }\n}\n"
	if got := InheritanceWarnings([]byte(site)); len(got) != 0 {
		t.Fatalf("want no warnings, got %v", got)
	}
}
