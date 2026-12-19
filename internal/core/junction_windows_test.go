package core

import (
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"golang.org/x/sys/windows"

	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// makeJunction makes link a junction (a mount point) to target, which any
// user may do, unlike a symbolic link.
func makeJunction(link, target string) error {
	if err := os.Mkdir(link, 0o755); err != nil {
		return err
	}
	p, err := windows.UTF16PtrFromString(link)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	sub := utf16.Encode([]rune(`\??\` + target))
	prn := utf16.Encode([]rune(target))
	path := append(append(append(append([]uint16{}, sub...), 0), prn...), 0)
	buf := make([]byte, 16+2*len(path))
	binary.LittleEndian.PutUint32(buf[0:], 0xA0000003) // IO_REPARSE_TAG_MOUNT_POINT
	binary.LittleEndian.PutUint16(buf[4:], uint16(8+2*len(path)))
	binary.LittleEndian.PutUint16(buf[8:], 0)
	binary.LittleEndian.PutUint16(buf[10:], uint16(2*len(sub)))
	binary.LittleEndian.PutUint16(buf[12:], uint16(2*(len(sub)+1)))
	binary.LittleEndian.PutUint16(buf[14:], uint16(2*len(prn)))
	for i, c := range path {
		binary.LittleEndian.PutUint16(buf[16+2*i:], c)
	}
	var n uint32
	return windows.DeviceIoControl(h, 0x000900A4, &buf[0], uint32(len(buf)), nil, 0, &n, nil) // FSCTL_SET_REPARSE_POINT
}

// TestEnvFileCheckedOnEveryRead: an env file that passed the D60 check when
// its reference was created is checked again before every read. A folder on
// its path replaced by a junction to another folder (holding someone else's
// key) refuses the server's start, and that key never reaches it.
func TestEnvFileCheckedOnEveryRead(t *testing.T) {
	t.Parallel()
	e := newM5Env(t, m5Options{mcp: fakebackend.MCPPackOptions{RequireKey: true}})
	e.enableMCP(e.tenant, fakebackend.MCPPackID)
	e.whitelistIn(e.tenant, fakebackend.MCPPackID, "repository", "a/b", "")
	tp := "/tenants/" + e.tenant
	sub := filepath.Join(e.envDir, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(sub, "keys.env")
	if err := os.WriteFile(file, []byte("FAKE_API_KEY="+secretKey+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var ref struct{ ID string }
	_ = json.Unmarshal(e.apiOK(alex, 201, "POST", tp+"/credentials", map[string]any{"provider": "env_file", "file": file,
		"variables": []string{"FAKE_API_KEY"}, "reason": reason("env file")}), &ref)
	e.apiOK(alex, 201, "POST", tp+"/connections", map[string]any{"pack_id": "fakemcp", "name": "mcp", "upstream_url": "api.example.test",
		"credential_ref_id": ref.ID, "reason": reason("connection")})
	if echo := mcpEcho(t, e.exec("fakemcp", "echo", "--repo", "a/b")); echo.Env["FAKE_API_KEY"] != secretKey {
		t.Fatal("the allowed env file was not read")
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "keys.env"), []byte("FAKE_API_KEY="+secretOther+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(sub); err != nil {
		t.Fatal(err)
	}
	if err := makeJunction(sub, outside); err != nil {
		t.Fatalf("making a junction: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(sub) })
	r := e.exec("fakemcp", "echo", "--repo", "a/b")
	if r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), "not inside a folder") || strings.Contains(string(r.Stdout), secretOther) {
		t.Errorf("an env file through a junction: %s", brief(r))
	}
}
