package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

var kubeconfigLockWait = 10 * time.Second

type kubeconfigEntry struct {
	Name                     string
	Server                   string
	CertificateAuthorityData string
	Command                  string
	Args                     []string
}

func kubeconfigPath(flag string) (string, error) {
	if flag != "" {
		return flag, nil
	}

	for _, path := range filepath.SplitList(os.Getenv("KUBECONFIG")) {
		if path != "" {
			return path, nil
		}
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("finding home directory: %w", err)
	}

	return filepath.Join(home, ".kube", "config"), nil
}

// kubeconfig is a kubeconfig file parsed as YAML nodes, so entries panda
// doesn't touch keep their order and comments.
type kubeconfig struct {
	path     string
	original []byte
	doc      *yaml.Node
}

func readKubeconfig(path string) (*kubeconfig, error) {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("reading kubeconfig: %w", err)
	}

	doc := &yaml.Node{Kind: yaml.DocumentNode}
	if len(bytes.TrimSpace(data)) > 0 {
		if err := yaml.Unmarshal(data, doc); err != nil {
			return nil, fmt.Errorf("parsing kubeconfig %s: %w", path, err)
		}
	}

	if len(doc.Content) == 0 {
		doc.Content = []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
			yamlString("apiVersion"), yamlString("v1"),
			yamlString("kind"), yamlString("Config"),
		}}}
	}

	if doc.Kind != yaml.DocumentNode || doc.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("kubeconfig %s is not a YAML mapping", path)
	}

	return &kubeconfig{path: path, original: data, doc: doc}, nil
}

// checkOwnership fails when an entry with one of the names exists that panda
// doesn't manage. panda manages a user that runs 'panda kube token', a context
// that points at that user, and the cluster that context, or with no context
// that user, stands for.
func (k *kubeconfig) checkOwnership(entries []kubeconfigEntry) error {
	var foreign []string

	for _, entry := range entries {
		cluster := yamlNamed(k.list("clusters"), entry.Name)
		context := yamlNamed(k.list("contexts"), entry.Name)
		user := yamlNamed(k.list("users"), entry.Name)

		ownsUser := user != nil && runsPandaKubeToken(user)
		if user != nil && !ownsUser {
			foreign = append(foreign, fmt.Sprintf("user %q", entry.Name))
		}

		contextBody := yamlChild(context, "context")
		ownsContext := context != nil && ownsUser && yamlScalar(yamlChild(contextBody, "user")) == entry.Name
		if context != nil && !ownsContext {
			foreign = append(foreign, fmt.Sprintf("context %q", entry.Name))
		}

		ownsCluster := (ownsContext && yamlScalar(yamlChild(contextBody, "cluster")) == entry.Name) ||
			(context == nil && ownsUser)
		if cluster != nil && !ownsCluster {
			foreign = append(foreign, fmt.Sprintf("cluster %q", entry.Name))
		}
	}

	if len(foreign) > 0 {
		return fmt.Errorf("kubeconfig %s already has %s, which panda doesn't manage; "+
			"rename or delete them, or leave those clusters out with --cluster", k.path, strings.Join(foreign, ", "))
	}

	return nil
}

func (k *kubeconfig) apply(entries []kubeconfigEntry) {
	for _, entry := range entries {
		cluster := yamlUpsertNamed(k.list("clusters"), entry.Name, "cluster")
		yamlSetString(cluster, "server", entry.Server)

		if entry.CertificateAuthorityData != "" {
			yamlSetString(cluster, "certificate-authority-data", entry.CertificateAuthorityData)
		} else {
			yamlDelete(cluster, "certificate-authority-data")
		}

		context := yamlUpsertNamed(k.list("contexts"), entry.Name, "context")
		yamlSetString(context, "cluster", entry.Name)
		yamlSetString(context, "user", entry.Name)

		args := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		for _, arg := range entry.Args {
			args.Content = append(args.Content, yamlString(arg))
		}

		user := yamlUpsertNamed(k.list("users"), entry.Name, "user")
		yamlSet(user, "exec", &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
			yamlString("apiVersion"), yamlString(kubeExecAPIVersion),
			yamlString("command"), yamlString(entry.Command),
			yamlString("args"), args,
			yamlString("interactiveMode"), yamlString("Never"),
			yamlString("provideClusterInfo"), {Kind: yaml.ScalarNode, Tag: "!!bool", Value: "true"},
		}})
	}
}

func (k *kubeconfig) encode() ([]byte, error) {
	var buf bytes.Buffer

	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)

	if err := enc.Encode(k.doc); err != nil {
		return nil, fmt.Errorf("encoding kubeconfig: %w", err)
	}

	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("encoding kubeconfig: %w", err)
	}

	return buf.Bytes(), nil
}

func (k *kubeconfig) list(key string) *yaml.Node {
	root := k.doc.Content[0]

	seq := yamlChild(root, key)
	if seq == nil || seq.Kind != yaml.SequenceNode {
		seq = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		yamlSet(root, key, seq)
	}

	return seq
}

// writeKubeconfig adds or updates the entries in the kubeconfig at path while
// holding kubectl's lock, and reports whether the file changed. It writes
// nothing when an entry's name belongs to an entry panda doesn't manage.
func writeKubeconfig(path string, entries []kubeconfigEntry) (bool, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false, fmt.Errorf("creating kubeconfig directory: %w", err)
	}

	unlock, err := lockKubeconfig(path)
	if err != nil {
		return false, err
	}
	defer unlock()

	k, err := readKubeconfig(path)
	if err != nil {
		return false, err
	}

	if err := k.checkOwnership(entries); err != nil {
		return false, err
	}

	k.apply(entries)

	data, err := k.encode()
	if err != nil {
		return false, err
	}

	if bytes.Equal(data, k.original) {
		return false, nil
	}

	target := path
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		target = resolved
	}

	if err := writeFileAtomic(target, data); err != nil {
		return false, fmt.Errorf("writing kubeconfig: %w", err)
	}

	return true, nil
}

// lockKubeconfig takes the lock kubectl takes before writing a kubeconfig:
// the file <path>.lock, created exclusively.
func lockKubeconfig(path string) (func(), error) {
	lock := path + ".lock"
	deadline := time.Now().Add(kubeconfigLockWait)

	for {
		f, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_ = f.Close()

			return func() { _ = os.Remove(lock) }, nil
		}

		if !errors.Is(err, fs.ErrExist) {
			return nil, fmt.Errorf("locking kubeconfig: %w", err)
		}

		if time.Now().After(deadline) {
			return nil, fmt.Errorf("kubeconfig is locked by %s; delete it if no kubectl is running", lock)
		}

		time.Sleep(100 * time.Millisecond)
	}
}

func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()

		return err
	}

	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()

		return err
	}

	if err := tmp.Close(); err != nil {
		return err
	}

	return os.Rename(tmp.Name(), path)
}

func runsPandaKubeToken(user *yaml.Node) bool {
	exec := yamlChild(yamlChild(user, "user"), "exec")
	command := strings.TrimSuffix(filepath.Base(yamlScalar(yamlChild(exec, "command"))), ".exe")
	args := yamlChild(exec, "args")

	return command == "panda" && args != nil && args.Kind == yaml.SequenceNode && len(args.Content) >= 2 &&
		args.Content[0].Value == "kube" && args.Content[1].Value == "token"
}

func yamlString(value string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
}

func yamlScalar(node *yaml.Node) string {
	if node == nil || node.Kind != yaml.ScalarNode {
		return ""
	}

	return node.Value
}

func yamlChild(mapping *yaml.Node, key string) *yaml.Node {
	if mapping == nil || mapping.Kind != yaml.MappingNode {
		return nil
	}

	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return mapping.Content[i+1]
		}
	}

	return nil
}

func yamlSet(mapping *yaml.Node, key string, value *yaml.Node) {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			mapping.Content[i+1] = value

			return
		}
	}

	mapping.Content = append(mapping.Content, yamlString(key), value)
}

// yamlSetString sets key to value, keeping the existing scalar's style and
// comments.
func yamlSetString(mapping *yaml.Node, key, value string) {
	if existing := yamlChild(mapping, key); existing != nil && existing.Kind == yaml.ScalarNode {
		existing.Tag = "!!str"
		existing.Value = value

		return
	}

	yamlSet(mapping, key, yamlString(value))
}

func yamlDelete(mapping *yaml.Node, key string) {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			mapping.Content = append(mapping.Content[:i], mapping.Content[i+2:]...)

			return
		}
	}
}

func yamlNamed(seq *yaml.Node, name string) *yaml.Node {
	for _, item := range seq.Content {
		if yamlScalar(yamlChild(item, "name")) == name {
			return item
		}
	}

	return nil
}

func yamlUpsertNamed(seq *yaml.Node, name, bodyKey string) *yaml.Node {
	item := yamlNamed(seq, name)
	if item == nil {
		item = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{yamlString("name"), yamlString(name)}}
		seq.Content = append(seq.Content, item)
	}

	body := yamlChild(item, bodyKey)
	if body == nil || body.Kind != yaml.MappingNode {
		body = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		yamlSet(item, bodyKey, body)
	}

	return body
}
