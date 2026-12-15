package tracksync

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/matveynator/netchan/v2"
)

type Control struct{ Address, Path string }

type credential struct {
	Certificate []byte
	Token       []byte
}

type message struct {
	Token         []byte
	Mode, Text    string
	Final, Failed bool
}

func LocalControl(instance string, dataPaths ...string) (Control, error) {
	var directory string
	if len(dataPaths) > 0 {
		directory = dataPaths[0]
	}
	if directory == "" {
		config, err := os.UserConfigDir()
		if err != nil {
			return Control{}, err
		}
		directory = filepath.Join(config, "chicha-isotope-map")
	}
	fingerprint := sha256.Sum256([]byte(instance))
	port := 20000 + (int(fingerprint[0])<<8|int(fingerprint[1]))%29000
	return Control{net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), filepath.Join(directory, "sync", fmt.Sprintf("%x.json", fingerprint[:12]))}, nil
}

// Active distinguishes a stopped instance from a live listener with stale or inaccessible credentials.
func (control Control) Active() bool {
	connection, err := net.DialTimeout("tcp", control.Address, 250*time.Millisecond)
	if err != nil {
		return false
	}
	_ = connection.Close()
	return true
}

func (control Control) Serve(stop <-chan struct{}, runner Runner) (<-chan struct{}, error) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	certificate := x509.Certificate{SerialNumber: big.NewInt(now.UnixNano()), Subject: pkix.Name{CommonName: "Chicha Sync"}, DNSNames: []string{"localhost"}, NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(20, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, &certificate, &certificate, public, private)
	if err != nil {
		return nil, err
	}
	token := make([]byte, 32)
	if _, err := rand.Read(token); err != nil {
		return nil, err
	}
	listener, err := netchan.Listen[message](control.Address, netchan.Config{TLS: &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: private}}}})
	if err != nil {
		return nil, err
	}
	if err := control.store(credential{pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), token}); err != nil {
		_ = listener.Close()
		return nil, err
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer listener.Close()
		var active <-chan struct{}
		for {
			select {
			case <-stop:
				if active != nil {
					<-active
				}
				return
			case <-active:
				active = nil
			case connection, ok := <-listener.Channels:
				if !ok {
					return
				}
				if active != nil {
					select {
					case <-active:
					default:
						go reject(connection)
						continue
					}
				}
				finished := make(chan struct{})
				active = finished
				go handleSession(stop, finished, connection, runner, token)
			}
		}
	}()
	return done, nil
}

func reject(connection *netchan.Channel[message]) {
	defer connection.Abort()
	select {
	case <-connection.Receive:
		deliverFinal(connection, connection.Done, message{Text: "Сверка уже запущена", Final: true, Failed: true})
	case <-connection.Done:
	case <-time.After(5 * time.Second):
	}
}

func handleSession(serverStop <-chan struct{}, finished chan<- struct{}, connection *netchan.Channel[message], runner Runner, token []byte) {
	defer func() {
		if finished != nil {
			close(finished)
		}
	}()
	defer connection.Abort()
	var request message
	select {
	case request = <-connection.Receive:
	case <-connection.Done:
		return
	case <-serverStop:
		return
	case <-time.After(5 * time.Second):
		return
	}
	if subtle.ConstantTimeCompare(request.Token, token) != 1 || !ValidMode(request.Mode) {
		return
	}
	stop := make(chan struct{})
	defer close(stop)
	sessionStop := make(chan struct{})
	go func() {
		defer close(sessionStop)
		select {
		case <-stop:
		case <-serverStop:
		case <-connection.Done:
		}
	}()
	writer := sessionWriter{connection: connection, stop: sessionStop}
	err := runner.Run(sessionStop, request.Mode, writer)
	close(finished)
	finished = nil
	final := message{Final: true}
	if err != nil {
		final.Failed, final.Text = true, err.Error()
	}
	if !stopped(sessionStop) {
		deliverFinal(connection, sessionStop, final)
	}
}

func deliverFinal(connection *netchan.Channel[message], stop <-chan struct{}, final message) {
	sent := make(chan struct{})
	go func() { defer close(sent); _ = connection.Deliver(final) }()
	select {
	case <-sent:
	case <-stop:
	case <-time.After(5 * time.Second):
	}
}

func stopped(stop <-chan struct{}) bool {
	select {
	case <-stop:
		return true
	default:
		return false
	}
}

type sessionWriter struct {
	connection *netchan.Channel[message]
	stop       <-chan struct{}
}

func (writer sessionWriter) Write(payload []byte) (int, error) {
	select {
	case writer.connection.Send <- message{Text: string(payload)}:
		return len(payload), nil
	case <-writer.stop:
		return 0, io.ErrClosedPipe
	case <-writer.connection.Done:
		return 0, io.ErrClosedPipe
	}
}

func (control Control) store(key credential) error {
	dir := filepath.Dir(control.Path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, "sync-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = json.NewEncoder(file).Encode(key)
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), control.Path)
}

func (control Control) Call(stop <-chan struct{}, mode string, out io.Writer) error {
	// #nosec G304 -- the path is derived from the local instance and owner configuration directory.
	encoded, err := os.ReadFile(control.Path)
	if err != nil {
		return err
	}
	var key credential
	if err := json.Unmarshal(encoded, &key); err != nil {
		return err
	}
	pool := x509.NewCertPool()
	if len(key.Token) != 32 || !pool.AppendCertsFromPEM(key.Certificate) {
		return errors.New("invalid local sync credentials")
	}
	connection, err := netchan.Dial[message](control.Address, netchan.Config{TLS: &tls.Config{MinVersion: tls.VersionTLS13, ServerName: "localhost", RootCAs: pool}})
	if err != nil {
		return err
	}
	defer connection.Abort()
	select {
	case connection.Send <- message{Token: key.Token, Mode: mode}:
	case <-stop:
		return io.ErrClosedPipe
	case <-connection.Done:
		return io.ErrUnexpectedEOF
	}
	for {
		select {
		case <-stop:
			return io.ErrClosedPipe
		case reply, ok := <-connection.Receive:
			if !ok {
				return io.ErrUnexpectedEOF
			}
			if reply.Failed {
				return errors.New(reply.Text)
			}
			if reply.Final {
				return nil
			}
			if _, err := io.WriteString(out, reply.Text); err != nil {
				return err
			}
		}
	}
}
