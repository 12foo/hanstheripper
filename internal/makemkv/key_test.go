package makemkv

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFetchBetaKey(t *testing.T) {
	key := "T-" + strings.Repeat("a", 66)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("User-Agent"); got == "" {
			t.Errorf("request has no user agent")
		}
		w.Write([]byte("<html><body><p>Current beta key: " + key + "</p></body></html>"))
	}))
	defer server.Close()

	got, err := FetchBetaKey(context.Background(), server.URL)
	if err != nil {
		t.Fatalf("FetchBetaKey: %v", err)
	}
	if got != key {
		t.Fatalf("key = %q, want %q", got, key)
	}
}

func TestFetchBetaKeyReportsAMissingKey(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("<html><body>no key here</body></html>"))
	}))
	defer server.Close()

	_, err := FetchBetaKey(context.Background(), server.URL)
	if err == nil {
		t.Fatal("FetchBetaKey accepted a page without a key")
	}
	if !strings.Contains(err.Error(), "contains no beta key") {
		t.Fatalf("error = %v", err)
	}
}

func TestFetchBetaKeyReportsAHTTPError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "gone", http.StatusGone)
	}))
	defer server.Close()

	_, err := FetchBetaKey(context.Background(), server.URL)
	if err == nil {
		t.Fatal("FetchBetaKey accepted a failing HTTP status")
	}
	if !strings.Contains(err.Error(), "410") {
		t.Fatalf("error = %v", err)
	}
}

func TestKeyProblemMessage(t *testing.T) {
	cases := []struct {
		name string
		line string
		want bool
	}{
		{"invalid stored key", `MSG:5020,516,0,"The stored activation key is invalid.","The stored activation key is invalid."`, true},
		{"evaluation expired", `MSG:5052,0,0,"Evaluation period has expired. Please purchase an activation key.","Evaluation period has expired. Please purchase an activation key."`, true},
		{"temporary key expired", `MSG:1,0,1,"Your temporary key has expired and was removed. Please restart the application.","Your temporary key has expired and was removed."`, true},
		{"activation key invalid", `MSG:9999,0,1,"The stored activation key is invalid.","The stored activation key is invalid."`, true},
		{"registration prompt", `MSG:1,0,1,"Please enter the registration (license) key.","Please enter the registration (license) key."`, true},
		{"version message", `MSG:1005,0,1,"MakeMKV v1.2.3 started","%1 started","MakeMKV v1.2.3"`, false},
		{"title info", `TINFO:0,16,0,"C1"`, false},
		{"progress", `PRGV:10,10,100`, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, ok := keyProblemMessage(c.line)
			if ok != c.want {
				t.Fatalf("keyProblemMessage = %v, want %v", ok, c.want)
			}
		})
	}
}

func TestInfoReportsARejectedKey(t *testing.T) {
	driver := ripDriver(t, &ripRunner{
		lines: []string{`MSG:5020,516,0,"The stored activation key is invalid.","The stored activation key is invalid."`},
		exit:  253,
	})

	_, err := driver.Info(context.Background(), "/dev/sr0", nil)
	if !errors.Is(err, ErrKeyRejected) {
		t.Fatalf("Info error = %v, want ErrKeyRejected", err)
	}
}

func TestInfoIgnoresAKeyWarningWhenTheDiscWasRead(t *testing.T) {
	driver := ripDriver(t, &ripRunner{
		lines: []string{
			`MSG:5052,0,0,"Evaluation period has expired. Please purchase an activation key.","Evaluation period has expired."`,
			`TINFO:0,16,0,"C1"`,
			`TINFO:0,9,0,"0:10:00"`,
		},
	})

	info, err := driver.Info(context.Background(), "/dev/sr0", nil)
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	if len(info.Titles) != 1 {
		t.Fatalf("got %d titles, want 1", len(info.Titles))
	}
}

func TestRipReportsARejectedKey(t *testing.T) {
	driver := ripDriver(t, &ripRunner{
		lines: []string{`MSG:5020,516,0,"The stored activation key is invalid.","The stored activation key is invalid."`},
		exit:  253,
	})

	_, err := driver.Rip(context.Background(), RipRequest{
		Dev: "/dev/sr0", TitleIndex: 1, OutDir: t.TempDir(),
	})
	if !errors.Is(err, ErrKeyRejected) {
		t.Fatalf("Rip error = %v, want ErrKeyRejected", err)
	}
}
