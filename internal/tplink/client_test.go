package tplink

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func TestReadSGWebSession(t *testing.T) {
	const password = "fixture-password"
	const sequence = 410009
	const token = "fixture-token"
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	public := []string{rsaKey.N.Text(16), "010001"}

	for _, scenario := range []string{"success", "details", "mesh unavailable", "login rejected", "login locked", "session conflict", "unexplained 403"} {
		t.Run(scenario, func(t *testing.T) {
			type exchange struct {
				Key, IV string
			}
			var session exchange
			var calls []string
			var mu sync.Mutex
			mux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				form := r.URL.Query().Get("form")
				calls = append(calls, form)
				if r.Method != http.MethodPost {
					t.Error("router request was not POST")
				}
				write := func(data any) {
					_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": data})
				}
				wrap := func(body string) {
					crypto := sessionCrypto{key: []byte(session.Key), iv: []byte(session.IV)}
					write(crypto.encrypt(body))
				}
				switch form {
				case "config":
					write(map[string]any{"certification": []string{"SG CLS L1 STAGE2"}})
				case "keys":
					if err := r.ParseForm(); err != nil || r.PostForm.Get("operation") != "read" {
						t.Error("password key request did not match the browser's form")
					}
					write(map[string]any{"password": public})
				case "auth":
					if err := r.ParseForm(); err != nil || r.PostForm.Get("operation") != "read" {
						t.Error("session key request did not match the browser's form")
					}
					write(map[string]any{"key": public, "seq": "410009"})
				case "login":
					rawForm, err := io.ReadAll(r.Body)
					if err != nil || !strings.HasPrefix(string(rawForm), "sign=") || r.Header.Get("Cache-Control") != "no-cache" {
						t.Error("login request did not match the browser's form encoding")
						return
					}
					body, _ := url.ParseQuery(string(rawForm))
					data := body.Get("data")
					encrypted, err := hex.DecodeString(body.Get("sign"))
					if err != nil || len(encrypted) != rsaKey.Size()*3 {
						t.Error("invalid login signature length")
						return
					}
					var signature strings.Builder
					for len(encrypted) > 0 {
						block, err := rsa.DecryptOAEP(sha1.New(), rand.Reader, rsaKey, encrypted[:rsaKey.Size()], nil)
						if err != nil {
							t.Error("login signature did not decrypt")
							return
						}
						signature.Write(block)
						encrypted = encrypted[rsaKey.Size():]
					}
					fields, _ := url.ParseQuery(signature.String())
					expected := sha256.Sum256([]byte("admin" + password))
					if fields.Get("h") != hex.EncodeToString(expected[:]) || fields.Get("s") != strconv.Itoa(sequence+len(data)) {
						t.Error("incorrect password digest or sequence")
					}
					session = exchange{Key: fields.Get("k"), IV: fields.Get("i")}
					plaintext, ok := decryptFixture(data, session.Key, session.IV)
					if !ok {
						t.Error("login body did not decrypt")
						return
					}
					login, _ := url.ParseQuery(plaintext)
					wrapped, err := hex.DecodeString(login.Get("password"))
					if err != nil {
						t.Error("encrypted password is malformed")
						return
					}
					decoded, err := rsa.DecryptPKCS1v15(rand.Reader, rsaKey, wrapped)
					if err != nil || string(decoded) != password || login.Get("operation") != "login" || login.Has("confirm") {
						t.Error("incorrect login fields or session takeover requested")
					}
					switch scenario {
					case "login rejected":
						wrap(`{"success":false,"data":{"serverDetail":"sensitive"}}`)
						return
					case "login locked":
						w.WriteHeader(http.StatusForbidden)
						wrap(`{"success":false,"errorcode":"exceeded max attempts","data":{"serverDetail":"sensitive"}}`)
						return
					case "session conflict":
						w.WriteHeader(http.StatusForbidden)
						_, _ = io.WriteString(w, `{"success":false,"data":{"errorcode":"user conflict"}}`)
						return
					case "unexplained 403":
						w.WriteHeader(http.StatusForbidden)
						_, _ = io.WriteString(w, "sensitive internal error")
						return
					}
					http.SetCookie(w, &http.Cookie{Name: "sysauth", Value: "fixture-cookie"})
					wrap(`{"success":true,"data":{"stok":"fixture-token"}}`)
				default:
					cookie, err := r.Cookie("sysauth")
					if !strings.HasPrefix(r.URL.Path, luci+token+"/") || err != nil || cookie.Value != "fixture-cookie" {
						t.Error("authenticated request missing its session")
					}
					if err := r.ParseForm(); err != nil {
						t.Error(err)
						return
					}
					data := r.PostForm.Get("data")
					hash := sha256.Sum256([]byte(data))
					fields := fmt.Sprintf("h=%x&s=%d", hash, sequence+len(data))
					var expected string
					for _, part := range []string{fields[:53], fields[53:]} {
						mac := hmac.New(sha256.New, []byte("k="+session.Key+"&i="+session.IV))
						_, _ = mac.Write([]byte(part))
						expected += fmt.Sprintf("%x", mac.Sum(nil))
					}
					if r.PostForm.Get("sign") != expected {
						t.Error("invalid authenticated request signature")
					}
					plain, ok := decryptFixture(data, session.Key, session.IV)
					operation := "read"
					switch form {
					case "logout":
						operation = "write"
					case "vs", "log":
						operation = "load"
					case "slave_cmd":
						operation = "slave_get_info"
					}
					if !ok || plain != "operation="+operation {
						t.Error("unexpected authenticated request body")
					}
					switch form {
					case "all":
						wrap(`{"success":true,"data":{"conn_type":"dhcp","wan_ipv4_uptime":"120","access_devices_wired":[],"access_devices_wireless_host":[{"name":"private client"}]}}`)
					case "get_mesh_device_list_all":
						if scenario == "mesh unavailable" {
							wrap(`{"success":false,"data":{}}`)
						} else {
							wrap(`{"success":true,"data":[{"model":"RE653BE","mac":"00-11-22-33-44-55","status":1,"connect_type":"wired","client_num":"0"}]}`)
						}
					case "status_ipv4":
						wrap(`{"success":true,"data":{"wan_ipv4_ipaddr":"203.0.113.9"}}`)
					case "upgrade":
						wrap(`{"success":true,"data":{"firmware_version":"BE550 fixture","hardware_version":"v1"}}`)
					case "slave_cmd":
						wrap(`{"success":true,"data":[{"mac":"00:11:22:33:44:55","version":"RE653BE fixture"}]}`)
					case "vs":
						wrap(`{"success":true,"data":{"list":[{"name":"test forward","ipaddr":"192.168.1.5","external_port":"8443:8450","internal_port":443,"protocol":"tcp","enable":"on"}]}}`)
					case "log":
						wrap(`{"success":true,"data":[{"time":"yesterday","level":"info","type":"System","content":"fixture log"}]}`)
					case "logout":
						w.WriteHeader(http.StatusOK)
					default:
						t.Errorf("unexpected form %q", form)
					}
				}
			})
			server := httptest.NewServer(mux)
			defer server.Close()
			client := &Client{base: server.URL, http: server.Client()}
			read := client.Read
			if scenario == "details" {
				read = client.ReadDetails
			}
			snapshot, err := read(context.Background(), []byte(password))
			expectedCalls := []string{"config", "keys", "auth", "login"}
			switch scenario {
			case "login rejected":
				if !errors.Is(err, ErrLoginRejected) || strings.Contains(err.Error(), "sensitive") {
					t.Fatalf("unexpected login error: %v", err)
				}
			case "login locked":
				if !errors.Is(err, errLoginLocked) || strings.Contains(err.Error(), "sensitive") {
					t.Fatalf("unexpected lockout error: %v", err)
				}
			case "session conflict":
				if !errors.Is(err, errLoginConflict) {
					t.Fatalf("unexpected session conflict: %v", err)
				}
			case "unexplained 403":
				if err == nil || !strings.Contains(err.Error(), "HTTP 403") || strings.Contains(err.Error(), "sensitive") {
					t.Fatalf("unexpected HTTP 403 error: %v", err)
				}
			default:
				expectedCalls = append(expectedCalls, "all", "get_mesh_device_list_all")
				if scenario == "details" {
					expectedCalls = append(expectedCalls, "status_ipv4", "upgrade", "slave_cmd", "vs", "log")
				}
				expectedCalls = append(expectedCalls, "logout")
				router := snapshot.Router
				if router == nil || router.WiredClients == nil || *router.WiredClients != 0 || router.WiFiClients == nil || *router.WiFiClients != 1 || router.GuestClients != nil {
					t.Fatalf("incorrect router snapshot: %+v", snapshot)
				}
				if scenario == "mesh unavailable" {
					if err == nil || snapshot.Mesh != nil {
						t.Fatalf("mesh rejection should preserve only the router data: %+v, %v", snapshot, err)
					}
				} else if err != nil || len(snapshot.Mesh) != 1 || snapshot.Mesh[0].Model != "RE653BE" || snapshot.Mesh[0].Backhaul != "wired" ||
					snapshot.Mesh[0].Clients == nil || *snapshot.Mesh[0].Clients != 0 {
					t.Fatalf("incorrect EasyMesh snapshot: %+v, %v", snapshot.Mesh, err)
				}
				if scenario == "details" &&
					(snapshot.Firmware == nil || snapshot.Firmware.Hardware != "v1" || router.WANIPv4 != "203.0.113.9" ||
						snapshot.Mesh[0].Firmware != "RE653BE fixture" || len(snapshot.PortForwards) != 1 || snapshot.PortForwards[0].InternalPort != "443" ||
						len(snapshot.SystemLog) != 1 || snapshot.SystemLog[0].Message != "fixture log") {
					t.Fatalf("incorrect router details: %+v", snapshot)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(calls, expectedCalls) {
				t.Fatalf("unexpected call sequence %v", calls)
			}
		})
	}
}

func TestClientOriginOmitsDefaultPort(t *testing.T) {
	for address, expected := range map[string]string{
		"192.168.1.1:80":   "http://192.168.1.1",
		"[fd00::1]:80":     "http://[fd00::1]",
		"192.168.1.1:8080": "http://192.168.1.1:8080",
	} {
		client, err := New(address)
		if err != nil || client.base != expected {
			t.Fatalf("New(%s) = %+v, %v; want origin %s", address, client, err, expected)
		}
	}
}

func decryptFixture(encoded, key, iv string) (string, bool) {
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(data) == 0 || len(data)%aes.BlockSize != 0 || len(iv) != aes.BlockSize {
		return "", false
	}
	block, err := aes.NewCipher([]byte(key))
	if err != nil {
		return "", false
	}
	cipher.NewCBCDecrypter(block, []byte(iv)).CryptBlocks(data, data)
	pad := int(data[len(data)-1])
	if pad < 1 || pad > aes.BlockSize {
		return "", false
	}
	return string(data[:len(data)-pad]), true
}
