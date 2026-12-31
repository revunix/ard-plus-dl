// Package smb uploads finished downloads to an SMB share. Uploads are written
// under a temporary name first and renamed into place only when the complete
// file arrived, so a dropped connection never leaves a truncated episode
// under its final name.
package smb

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/hirochachacha/go-smb2"
)

// Target is a parsed SMB destination: smb://host[:port]/share[/base], optionally with user info.
type Target struct {
	Host     string
	Port     int
	Share    string
	BasePath string
	User     string
	Password string
	Domain   string
}

// ParseURL parses an SMB target URL. Credentials are normally passed
// separately; userinfo is accepted when present.
func ParseURL(raw string) (Target, error) {
	var target Target
	value := strings.TrimSpace(raw)
	if value == "" {
		return target, errors.New("missing SMB URL")
	}
	if strings.HasPrefix(value, "//") {
		value = "smb:" + value
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return target, err
	}
	if !strings.EqualFold(parsed.Scheme, "smb") {
		return target, fmt.Errorf("unsupported scheme %q (want smb://host/share/path)", parsed.Scheme)
	}
	host := parsed.Hostname()
	if host == "" {
		return target, errors.New("missing SMB host")
	}
	port := 445
	if rawPort := parsed.Port(); rawPort != "" {
		number, parseErr := strconv.Atoi(rawPort)
		if parseErr != nil || number < 1 || number > 65535 {
			return target, fmt.Errorf("invalid SMB port %q", rawPort)
		}
		port = number
	}
	if parsed.User != nil {
		user := parsed.User.Username()
		target.Password, _ = parsed.User.Password()
		if domain, name, ok := strings.Cut(user, ";"); ok {
			target.Domain = domain
			target.User = name
		} else {
			target.User = user
		}
	}
	remote := strings.ReplaceAll(parsed.Path, "\\", "/")
	remote = strings.Trim(remote, "/")
	if remote == "" {
		return target, errors.New("missing SMB share")
	}
	segments := strings.Split(remote, "/")
	target.Host = host
	target.Port = port
	target.Share = segments[0]
	if len(segments) > 1 {
		target.BasePath = path.Join(segments[1:]...)
	}
	return target, nil
}

// Remote uploads files to one SMB target. A fresh connection is opened per
// upload, which keeps reconnects simple and lets a failed upload be retried
// by the caller without stale session state.
type Remote struct {
	target   Target
	user     string
	password string
	domain   string
}

// NewRemote builds a Remote. Explicit credentials win over userinfo in the
// URL; empty fields fall back to the URL values.
func NewRemote(target Target, user, password, domain string) *Remote {
	if user == "" {
		user = target.User
	}
	if password == "" {
		password = target.Password
	}
	if domain == "" {
		domain = target.Domain
	}
	return &Remote{target: target, user: user, password: password, domain: domain}
}

// Destination returns the share and base directory of the target.
func (r *Remote) Destination() string {
	if r.target.BasePath == "" {
		return r.target.Share
	}
	return r.target.Share + "/" + r.target.BasePath
}

// Put copies localPath to relPath below the target's base directory. The data
// is written to a temporary SMB file, its size is checked, and only then is
// it renamed to the final name.
func (r *Remote) Put(ctx context.Context, localPath, relPath string, progress func(done, total int)) error {
	info, err := os.Stat(localPath)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("not a regular file: %s", localPath)
	}
	rel := strings.Trim(filepathToSlash(relPath), "/")
	if rel == "" {
		return errors.New("empty remote path")
	}
	remotePath := path.Join(r.target.BasePath, rel)
	remoteDir := path.Dir(remotePath)

	address := net.JoinHostPort(r.target.Host, strconv.Itoa(r.target.Port))
	conn, err := (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext(ctx, "tcp", address)
	if err != nil {
		return fmt.Errorf("connect to %s: %w", address, err)
	}
	defer conn.Close()

	dialer := &smb2.Dialer{Initiator: &smb2.NTLMInitiator{
		User:     r.user,
		Password: r.password,
		Domain:   r.domain,
	}}
	session, err := dialer.DialContext(ctx, conn)
	if err != nil {
		return fmt.Errorf("SMB login as %q: %w", r.user, err)
	}
	defer func() { _ = session.Logoff() }()
	session = session.WithContext(ctx)

	share, err := session.Mount(r.target.Share)
	if err != nil {
		return fmt.Errorf("mount SMB share %q: %w", r.target.Share, err)
	}
	defer func() { _ = share.Umount() }()
	share = share.WithContext(ctx)

	if remoteDir != "." && remoteDir != "" {
		if err := share.MkdirAll(remoteDir, 0o755); err != nil {
			return fmt.Errorf("create SMB directory %q: %w", remoteDir, err)
		}
	}

	src, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer src.Close()

	tempName := remotePath + ".ard-plus-dl-part"
	_ = share.Remove(tempName)
	dst, err := share.OpenFile(tempName, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o666)
	if err != nil {
		return fmt.Errorf("create SMB file %q: %w", tempName, err)
	}
	reader := &progressReader{reader: src, total: info.Size(), progress: progress}
	written, copyErr := io.Copy(dst, reader)
	closeErr := dst.Close()
	if copyErr != nil {
		_ = share.Remove(tempName)
		return fmt.Errorf("upload %q: %w", remotePath, copyErr)
	}
	if closeErr != nil {
		_ = share.Remove(tempName)
		return fmt.Errorf("close SMB file %q: %w", tempName, closeErr)
	}
	if written != info.Size() {
		_ = share.Remove(tempName)
		return fmt.Errorf("upload %q incomplete: wrote %d of %d bytes", remotePath, written, info.Size())
	}

	// SMB rename does not replace an existing destination everywhere.
	_ = share.Remove(remotePath)
	if err := share.Rename(tempName, remotePath); err != nil {
		_ = share.Remove(tempName)
		return fmt.Errorf("rename SMB file to %q: %w", remotePath, err)
	}
	remoteInfo, err := share.Stat(remotePath)
	if err != nil {
		return fmt.Errorf("verify SMB file %q: %w", remotePath, err)
	}
	if remoteInfo.Size() != info.Size() {
		return fmt.Errorf("SMB file %q has %d bytes, want %d", remotePath, remoteInfo.Size(), info.Size())
	}
	return nil
}

type progressReader struct {
	reader   io.Reader
	total    int64
	done     int64
	progress func(done, total int)
}

func (p *progressReader) Read(buffer []byte) (int, error) {
	n, err := p.reader.Read(buffer)
	p.done += int64(n)
	if p.progress != nil && n > 0 {
		p.progress(int(p.done), int(p.total))
	}
	return n, err
}

func filepathToSlash(value string) string {
	return strings.ReplaceAll(value, string(os.PathSeparator), "/")
}
