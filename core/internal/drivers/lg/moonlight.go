package lg

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/netdial"
)

// The Homebrew Channel entry for com.limelight.webos points to this upstream
// release manifest. Pin the version and the release asset digest, rather than
// let an unattended change to the latest manifest choose an executable.
const (
	moonlightID          = "com.limelight.webos"
	moonlightVersion     = "1.6.36"
	moonlightManifestURL = "https://github.com/mariotaku/moonlight-tv/releases/download/v" + moonlightVersion + "/com.limelight.webos.manifest.json"
	moonlightManifestSHA = "15162f61688302fc44ea36c00503a304632663211308e7c45ff8f6b2c75f455b"
	moonlightIPK         = "com.limelight.webos_" + moonlightVersion + "_arm.ipk"
	lunaSend             = "/usr/bin/luna-send-pub "
	moonlightList        = lunaSend + "-n 1 luna://com.webos.applicationManager/dev/listApps '{\"subscribe\":false}'"
)

type moonlightManifest struct {
	ID, Version, IPKURL string
	IPKHash             struct{ SHA256 string }
}

func moonlightRepoURL(u *url.URL, test bool) bool {
	if u == nil || u.Scheme != "https" || u.User != nil {
		return false
	}
	if test {
		return net.ParseIP(u.Hostname()).IsLoopback()
	}
	switch u.Hostname() {
	case "github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com", "github-releases.githubusercontent.com":
		return u.Port() == "" || u.Port() == "443"
	}
	return false
}

// A custom repository and CA are exclusively for sealed simulator contracts.
// Refuse the override before SSH is opened, unless its destination is a
// numeric loopback address. BEAM_NO_DISCOVERY alone is a normal user setting.
func moonlightTestRepository(host string) (bool, error) {
	manifest, ca := os.Getenv("BEAM_TEST_MOONLIGHT_MANIFEST_URL"), os.Getenv("BEAM_TEST_MOONLIGHT_CA_FILE")
	if manifest == "" && ca == "" {
		return false, nil
	}
	if os.Getenv("BEAM_NO_DISCOVERY") != "1" || !net.ParseIP(host).IsLoopback() {
		return false, errors.New("a Moonlight test repository requires a numeric loopback TV and disabled discovery")
	}
	if manifest == "" || ca == "" {
		return false, errors.New("a Moonlight test repository requires both a manifest and a CA")
	}
	return true, nil
}

func downloadMoonlight(ctx context.Context, out io.Writer, test bool) ([]byte, error) {
	rawURL := moonlightManifestURL
	transport := &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		DialContext:         (netdial.Dialer{Timeout: 15 * time.Second}).DialContext,
		TLSHandshakeTimeout: 15 * time.Second,
	}
	defer transport.CloseIdleConnections()
	if test {
		rawURL = os.Getenv("BEAM_TEST_MOONLIGHT_MANIFEST_URL")
		ca, err := os.ReadFile(os.Getenv("BEAM_TEST_MOONLIGHT_CA_FILE"))
		if err != nil {
			return nil, errors.New("cannot read the test repository CA")
		}
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(ca) {
			return nil, errors.New("invalid test repository CA")
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
		transport.Proxy = nil
	}
	manifestURL, err := url.Parse(rawURL)
	if err != nil || !moonlightRepoURL(manifestURL, test) {
		return nil, errors.New("unsafe Moonlight repository URL")
	}
	client := &http.Client{Transport: transport, Timeout: 90 * time.Second, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) >= 10 || !moonlightRepoURL(r.URL, test) {
			return errors.New("unsafe Moonlight repository redirect")
		}
		return nil
	}}
	read := func(u *url.URL, limit int64) ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
		if err != nil {
			return nil, err
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, errors.New("couldn't reach the HTTPS Moonlight repository")
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("Moonlight repository returned HTTP %d", resp.StatusCode)
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		if err != nil || int64(len(data)) > limit {
			return nil, errors.New("couldn't read the Moonlight download within its size limit")
		}
		return data, nil
	}

	fmt.Fprintln(out, "Downloading Moonlight's release manifest...")
	data, err := read(manifestURL, 64*1024)
	if err != nil {
		return nil, err
	}
	name, hash, err := verifyMoonlightManifest(data, test)
	if err != nil {
		return nil, err
	}
	fmt.Fprintln(out, "Downloading Moonlight's package over HTTPS...")
	pkg, err := read(manifestURL.ResolveReference(&url.URL{Path: name}), 16*1024*1024)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(pkg)
	if !bytes.Equal(sum[:], hash) {
		return nil, errors.New("Moonlight package checksum mismatch")
	}
	fmt.Fprintln(out, "Moonlight package SHA-256 verified.")
	return pkg, nil
}

// Verify the published digest and expected identity before allowing the
// release manifest to choose the package's file and checksum.
func verifyMoonlightManifest(data []byte, test bool) (string, []byte, error) {
	if !test && fmt.Sprintf("%x", sha256.Sum256(data)) != moonlightManifestSHA {
		return "", nil, errors.New("Moonlight manifest checksum mismatch")
	}
	var m moonlightManifest
	if err := json.Unmarshal(data, &m); err != nil || m.ID != moonlightID || m.Version != moonlightVersion {
		return "", nil, errors.New("unexpected Moonlight release manifest")
	}
	if m.IPKURL != moonlightIPK {
		return "", nil, errors.New("unexpected Moonlight package name")
	}
	hash, err := hex.DecodeString(m.IPKHash.SHA256)
	if err != nil || len(hash) != sha256.Size {
		return "", nil, errors.New("Moonlight manifest has no valid SHA-256 checksum")
	}
	return m.IPKURL, hash, nil
}

type moonlightConnection struct {
	*devmodeSSH
	knownHosts string
}

func (s moonlightConnection) run(ctx context.Context, command string, in io.Reader) ([]byte, error) {
	limited, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	cmd := s.command(limited, s.knownHosts, command)
	var diag sshDiagnostic
	cmd.Stderr = &diag
	cmd.Stdin = in
	cmd.WaitDelay = time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	const replyLimit = 4 * 1024 * 1024
	data, err := io.ReadAll(io.LimitReader(stdout, replyLimit+1))
	if err != nil || len(data) > replyLimit {
		stop()
		_ = cmd.Wait()
		return nil, errors.New("couldn't read the Developer Mode reply within its size limit")
	}
	if err := cmd.Wait(); err != nil {
		if why := diag.reason(s.knownHosts); why != nil {
			return nil, why
		}
		if command == moonlightList {
			return nil, errors.New("is the TV on with Developer Mode enabled and its key authorized?")
		}
		return nil, err
	}
	return data, nil
}

type moonlightReply struct {
	ReturnValue *bool
	Apps        []struct{ ID string }
	Details     struct{ State string }
}

func (s moonlightConnection) installed(ctx context.Context) (bool, error) {
	data, err := s.run(ctx, moonlightList, nil)
	if err != nil {
		return false, fmt.Errorf("couldn't connect to LG Developer Mode: %w", err)
	}
	var reply moonlightReply
	if err := json.Unmarshal(data, &reply); err != nil || reply.ReturnValue == nil || !*reply.ReturnValue || reply.Apps == nil {
		return false, errors.New("LG refused Developer Mode's app list")
	}
	for _, app := range reply.Apps {
		if app.ID == moonlightID {
			return true, nil
		}
	}
	return false, nil
}

// The installation reply is a subscription. Its terminal state, not the SSH
// exit status or the first acknowledgement, tells us whether the commit happened.
func (s moonlightConnection) install(ctx context.Context, remoteFile string) (refused bool, err error) {
	limited, stop := context.WithTimeout(ctx, 2*time.Minute)
	defer stop()
	command := lunaSend + "-i luna://com.webos.appInstallService/dev/install '{\"id\":\"" + moonlightID + "\",\"ipkUrl\":\"" + remoteFile + "\",\"subscribe\":true}'"
	cmd := s.command(limited, s.knownHosts, command)
	var diag sshDiagnostic
	cmd.Stderr = &diag
	cmd.WaitDelay = time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return true, err
	}
	if err := cmd.Start(); err != nil {
		return true, err
	}
	defer func() {
		stop()
		_ = cmd.Wait()
		if err != nil {
			if why := diag.reason(s.knownHosts); why != nil {
				refused = true
				err = why
			}
		}
	}()
	dec := json.NewDecoder(io.LimitReader(stdout, 1024*1024))
	for {
		var reply moonlightReply
		if err := dec.Decode(&reply); err != nil {
			return false, errors.New("lost Moonlight installation confirmation")
		}
		state := strings.ToLower(reply.Details.State)
		if reply.ReturnValue != nil && !*reply.ReturnValue || strings.HasPrefix(state, "failed") {
			return true, errors.New("LG refused the Moonlight package")
		}
		if state == "installed" || strings.HasPrefix(state, "success") {
			return false, nil
		}
	}
}

var devmodeHostname = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]*$`)

func (c tvConf) installMoonlight(ctx context.Context, out io.Writer) (resultErr error) {
	if c.host == "" && override() == "" {
		return errors.New("select a configured LG TV before installing Moonlight")
	}
	ssh, err := c.prepareDevmodeSSH(true)
	if err != nil {
		return fmt.Errorf("Moonlight needs the TV's saved Developer Mode SSH connection: %w", err)
	}
	defer ssh.close()
	port, err := strconv.Atoi(ssh.port)
	if ssh.user != "prisoner" || err != nil || port < 1 || port > 65535 ||
		(net.ParseIP(ssh.host) == nil && !devmodeHostname.MatchString(ssh.host)) {
		return errors.New("invalid saved Developer Mode SSH connection")
	}
	testRepository, err := moonlightTestRepository(ssh.host)
	if err != nil {
		return err
	}
	connection := moonlightConnection{ssh, config.SecretFile("lg-devmode-known-hosts")}
	if err := prepareKnownHosts(connection.knownHosts); err != nil {
		return err
	}
	fmt.Fprintln(out, "Checking LG Developer Mode and installed apps...")
	present, err := connection.installed(ctx)
	if err != nil {
		return err
	}
	if present {
		fmt.Fprintln(out, "Moonlight is already installed; leaving it as it is.")
		return nil
	}
	pkg, err := downloadMoonlight(ctx, out, testRepository)
	if err != nil {
		return err
	}

	// A unique staging directory means that cleanup cannot remove
	// an existing application or another installer's package.
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	dir := "/media/developer/temp/rimokon-" + hex.EncodeToString(nonce[:])
	remoteFile := dir + "/moonlight.ipk"
	defer func() {
		// Attempt the cleanup even if Ctrl-C ended the main operation.
		if _, err := connection.run(context.WithoutCancel(ctx), "rm -rf "+dir, nil); err != nil {
			fmt.Fprintln(out, "Couldn't remove the temporary package from the TV:", dir)
			if resultErr == nil {
				resultErr = errors.New("temporary Moonlight package cleanup failed")
			}
		}
	}()
	fmt.Fprintln(out, "Uploading the verified package to the TV...")
	if _, err := connection.run(ctx, "mkdir -p /media/developer/temp && mkdir -m 755 "+dir+" && cat > "+remoteFile+" && chmod 644 "+remoteFile, bytes.NewReader(pkg)); err != nil {
		return fmt.Errorf("couldn't upload the Moonlight package; installation was not started: %w", err)
	}
	// Recheck just before asking the package manager. Do not update an app
	// installed while the package was downloading or being uploaded.
	if present, err := connection.installed(ctx); err != nil {
		return err
	} else if present {
		fmt.Fprintln(out, "Moonlight is already installed; leaving it as it is.")
		return nil
	}
	fmt.Fprintln(out, "Installing Moonlight on the TV...")
	refused, err := connection.install(ctx, remoteFile)
	if err == nil {
		fmt.Fprintln(out, "Moonlight installed.")
		return nil
	}
	// A lost terminal reply cannot tell us whether the package manager made
	// its commit. Reconcile if the connection has returned, never retry the
	// installation or remove an app based on an ambiguous response.
	present, checkErr := connection.installed(context.WithoutCancel(ctx))
	if refused && checkErr == nil && !present {
		return err
	}
	if !refused && checkErr == nil && present {
		fmt.Fprintln(out, "Moonlight is on the TV (seen after reconnecting; the installer's own answer was lost).")
		return nil
	}
	if checkErr != nil {
		err = fmt.Errorf("%w; recheck failed: %v", err, checkErr)
	}
	return fmt.Errorf("%w; installation outcome is uncertain, check the TV's apps before retrying", err)
}
