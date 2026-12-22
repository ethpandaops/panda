package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"golang.org/x/crypto/ssh"
	"golang.org/x/term"

	"github.com/ethpandaops/panda/pkg/sshaccess"
)

func (t *sshTarget) run(ctx context.Context, files sshFiles, command string, tty bool, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	signer, err := loadCertSigner(files)
	if err != nil {
		return 0, err
	}

	client, err := t.Dial(ctx, signer, sshaccess.KnownHosts{Path: files.knownHosts, Notify: stderr})
	if err != nil {
		return 0, err
	}
	defer func() { _ = client.Close() }()

	stop := context.AfterFunc(ctx, func() { _ = client.Close() })
	defer stop()

	session, err := client.NewSession()
	if err != nil {
		return 0, fmt.Errorf("opening a session on %s: %w", t.Host, err)
	}
	defer func() { _ = session.Close() }()

	session.Stdin, session.Stdout, session.Stderr = stdin, stdout, stderr

	if tty {
		restore, err := remoteTerminal(session, stdin)
		if err != nil {
			return 0, err
		}
		defer restore()
	}

	if command == "" {
		err = session.Shell()
		if err == nil {
			err = session.Wait()
		}
	} else {
		err = session.Run(command)
	}

	var exit *ssh.ExitError
	if errors.As(err, &exit) {
		return exit.ExitStatus(), nil
	}

	if err != nil && ctx.Err() != nil {
		return 0, ctx.Err()
	}

	return 0, err
}

func loadCertSigner(files sshFiles) (ssh.Signer, error) {
	keyData, err := os.ReadFile(files.key)
	if err != nil {
		return nil, fmt.Errorf("reading SSH key: %w", err)
	}

	key, err := ssh.ParsePrivateKey(keyData)
	if err != nil {
		return nil, fmt.Errorf("reading SSH key %s: %w", files.key, err)
	}

	certData, err := os.ReadFile(files.cert)
	if err != nil {
		return nil, fmt.Errorf("reading SSH certificate: %w", err)
	}

	parsed, _, _, _, err := ssh.ParseAuthorizedKey(certData)
	if err != nil {
		return nil, fmt.Errorf("reading SSH certificate %s: %w", files.cert, err)
	}

	cert, ok := parsed.(*ssh.Certificate)
	if !ok {
		return nil, fmt.Errorf("%s holds no certificate", files.cert)
	}

	return ssh.NewCertSigner(cert, key)
}

func remoteTerminal(session *ssh.Session, stdin io.Reader) (func(), error) {
	file, ok := stdin.(*os.File)
	if !ok || !term.IsTerminal(int(file.Fd())) {
		return nil, errors.New("-t needs a terminal on stdin")
	}

	fd := int(file.Fd())

	width, height, err := term.GetSize(fd)
	if err != nil {
		width, height = 80, 24
	}

	termType := os.Getenv("TERM")
	if termType == "" {
		termType = "xterm-256color"
	}

	modes := ssh.TerminalModes{ssh.ECHO: 1, ssh.TTY_OP_ISPEED: 14400, ssh.TTY_OP_OSPEED: 14400}
	if err := session.RequestPty(termType, height, width, modes); err != nil {
		return nil, fmt.Errorf("requesting a terminal: %w", err)
	}

	state, err := term.MakeRaw(fd)
	if err != nil {
		return nil, fmt.Errorf("setting up the terminal: %w", err)
	}

	stopResizing := forwardTerminalResizes(fd, session)

	return func() {
		stopResizing()
		_ = term.Restore(fd, state)
	}, nil
}
