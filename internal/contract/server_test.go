package contract_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/config"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
)

// The manifest digest pins both supported architectures of API 3.26.0.
const serverImage = "docker.io/dmstraub/gramps-webapi:v3.26.0@sha256:609a9811612e2fc4a29c527ef9f36a27dfff154fe7604a2f5342211002837a6c"

// The queued profile keeps its filesystem broker, result database and worker
// PID inside the container, so no host directory is mounted.
const queueDir = "/tmp/grmps-queue"

// dockerReady checks the daemon once and pulls the pinned image before the
// first contract starts. A missing daemon is a skip reason; a failed pull is an error.
var dockerReady = sync.OnceValues(func() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if output, err := exec.CommandContext(ctx, "docker", "version", "--format", "{{.Server.Version}}").CombinedOutput(); err != nil {
		return strings.TrimSpace(fmt.Sprintf("contract tests need a running Docker daemon: %v %s", err, output)), nil
	}
	if exec.CommandContext(ctx, "docker", "image", "inspect", serverImage).Run() == nil {
		return "", nil
	}
	pull, cancelPull := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancelPull()
	if output, err := exec.CommandContext(pull, "docker", "pull", "--quiet", serverImage).CombinedOutput(); err != nil {
		return "", fmt.Errorf("pull %s: %w\n%s", serverImage, err, output)
	}
	return "", nil
})

type contractServer struct {
	session
	container string
}

func startServer(t *testing.T) session {
	return startServerRole(t, 4)
}

func startServerRole(t *testing.T, role int) session {
	return startContainer(t, role, false).session
}

// startContainer runs a disposable single-tree API container signed in as a
// tree owner or site admin.
func startContainer(t *testing.T, role int, queued bool) *contractServer {
	t.Helper()
	if role != 4 && role != 5 {
		t.Fatal("invalid disposable owner/admin role")
	}
	name, serverURL, writer := runContainer(t, "grmps-contract", queued)
	password := addUser(t, name, "Alice", role, "")
	path := filepath.Join(t.TempDir(), "session.json")
	s := newSession(t, writer, []string{"--url", serverURL, "--config", path, "--timeout", "30s"})
	s.run(t, password+"\n", "auth", "login", "--username", "Alice", "--password", "@-")
	cfg, err := config.Load(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	s.control(t, serverURL, 5*time.Second, cfg.Tokens)
	if value := s.command(t, "", "status"); !gramps.SameMinor(value.Obj("gramps").Str("version"), schema.GrampsVersion) {
		t.Fatalf("contract image must contain a release of Gramps %s: %v", schema.GrampsVersion, value)
	}
	return &contractServer{session: s, container: name}
}

// runContainer runs a disposable API container serving tree, or every tree
// for *, on a loopback port and waits until it serves the pinned schema. Every
// database, cache and credential stays in the container, which is removed
// with the test; the suite never accepts an external API URL.
func runContainer(t *testing.T, tree string, queued bool) (name, serverURL string, writer gramps.Writer) {
	t.Helper()
	name = "grmps-contract-" + strings.ToLower(rand.Text())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 30*time.Second)
		defer cancel()
		if t.Failed() {
			logs, _ := exec.CommandContext(ctx, "docker", "logs", name).CombinedOutput()
			t.Logf("disposable server log: %s", logs)
		}
		if output, err := exec.CommandContext(ctx, "docker", "rm", "--force", "--volumes", name).CombinedOutput(); err != nil && !strings.Contains(string(output), "No such container") {
			t.Errorf("remove disposable container %s: %v\n%s", name, err, output)
		}
	})
	args := []string{"run", "--detach", "--name", name, "--publish", "127.0.0.1::5000"}
	for _, env := range containerEnv(tree, queued) {
		args = append(args, "--env", env)
	}
	args = append(args, serverImage)
	gunicorn := []string{"gunicorn", "-w", "1", "-b", "0.0.0.0:5000", "gramps_webapi.wsgi:app", "--timeout", "120"}
	if queued {
		// The image entrypoint runs the user migration, then execs this command.
		args = append(args, "sh", "-c", `mkdir -p `+queueDir+`/data `+queueDir+`/control && exec "$@"`, "sh")
	}
	docker(t, "", 2*time.Minute, append(args, gunicorn...)...)
	port := docker(t, "", 30*time.Second, "port", name, "5000/tcp")
	serverURL, err := localServerURL(string(port))
	if err != nil {
		t.Fatal(err)
	}
	client, writer, err := gramps.New(gramps.Config{URL: serverURL, Timeout: 5 * time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion})
	if err != nil {
		t.Fatal(err)
	}
	waitReady(t, client)
	return name, serverURL, writer
}

// addUser adds username to container with role, in tree unless it is empty,
// and returns the generated password, which only the container receives,
// through stdin.
func addUser(t *testing.T, container, username string, role int, tree string) string {
	t.Helper()
	password := rand.Text()
	command := `IFS= read -r password; exec python3 -m gramps_webapi user add ` + username + ` "$password" --role ` + strconv.Itoa(role)
	if tree != "" {
		command += " --tree " + tree
	}
	docker(t, password+"\n", 2*time.Minute, "exec", "--interactive", container, "sh", "-c", command)
	return password
}

// containerEnv serves tree and selects eager jobs, or for the queued profile
// a filesystem broker whose jobs stay pending until a test starts a worker.
func containerEnv(tree string, queued bool) []string {
	env := []string{"GRAMPSWEB_TREE=" + tree, "GRAMPSWEB_SECRET_KEY=" + rand.Text() + rand.Text(), "GRAMPSWEB_DISABLE_TELEMETRY=true"}
	if !queued {
		return append(env, "GRAMPSWEB_CELERY_CONFIG__task_always_eager=true", "GRAMPSWEB_CELERY_CONFIG__task_eager_propagates=true",
			"GRAMPSWEB_CELERY_CONFIG__task_store_eager_result=true",
			"GRAMPSWEB_CELERY_CONFIG__broker_url=memory://", "GRAMPSWEB_CELERY_CONFIG__result_backend=cache+memory://")
	}
	return append(env, "GRAMPSWEB_CELERY_CONFIG__task_always_eager=false",
		"GRAMPSWEB_CELERY_CONFIG__broker_url=filesystem://",
		"GRAMPSWEB_CELERY_CONFIG__result_backend=db+sqlite:///"+queueDir+"/results.sqlite",
		"GRAMPSWEB_CELERY_CONFIG__broker_transport_options__data_folder_in="+queueDir+"/data",
		"GRAMPSWEB_CELERY_CONFIG__broker_transport_options__data_folder_out="+queueDir+"/data",
		"GRAMPSWEB_CELERY_CONFIG__broker_transport_options__control_folder="+queueDir+"/control",
		"GRAMPSWEB_CELERY_CONFIG__broker_transport_options__polling_interval=0.1")
}

// checkGenerated runs a generator script from the repository in a disposable
// container, passing it on stdin, and compares its output with the embedded
// file; GRMPS_CONTRACT_REGENERATE=1 (make schemas) rewrites the file instead.
func checkGenerated(t *testing.T, script, embedded string, same func(embedded, generated []byte) error) {
	t.Helper()
	body, err := os.ReadFile(script)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", "run", "--rm", "--interactive", "--entrypoint", "python3", serverImage, "-")
	var generated, diagnostics bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(body), &generated, &diagnostics
	if err := cmd.Run(); err != nil {
		t.Fatalf("%s in the contract image: %v\n%s", filepath.Base(script), err, diagnostics.String())
	}
	if os.Getenv("GRMPS_CONTRACT_REGENERATE") == "1" {
		if err := os.WriteFile(embedded, generated.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	current, err := os.ReadFile(embedded)
	if err != nil {
		t.Fatal(err)
	}
	if err := same(current, generated.Bytes()); err != nil {
		t.Fatal(err)
	}
}

func docker(t *testing.T, input string, limit time.Duration, args ...string) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stdin = strings.NewReader(input)
	// Callers parse stdout; diagnostics such as Podman's Docker-emulation notice stay on stderr.
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		// Do not print the argument list: run includes the temporary secret key.
		t.Fatalf("docker %s failed: %v\n%s%s", args[0], err, output, stderr.Bytes())
	}
	return output
}

func localServerURL(port string) (string, error) {
	address := strings.TrimSpace(port)
	host, number, err := net.SplitHostPort(address)
	portNumber, numberErr := strconv.Atoi(number)
	if err != nil || numberErr != nil || portNumber < 1 || portNumber > 65535 || host != "127.0.0.1" {
		return "", fmt.Errorf("expected one local Docker port mapping, got %q", address)
	}
	return "http://" + address, nil
}

func waitReady(t *testing.T, client *gramps.Client) {
	t.Helper()
	expected := pinnedOpenAPISchema(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	for {
		response, err := client.Do(ctx, gramps.Request{Method: "GET", Path: "openapi.json", NoAuth: true})
		if err == nil {
			var spec resource.Object
			if jsoninput.Decode(response.Body, &spec) == nil && spec.Obj("info").Str("version") != "" {
				if err := compareOpenAPISchema(expected, spec); err != nil {
					t.Fatal(err)
				}
				return
			}
		}
		select {
		case <-ctx.Done():
			t.Fatalf("disposable Gramps Web did not become ready: %v (last request: %v)", ctx.Err(), err)
		case <-time.After(500 * time.Millisecond):
		}
	}
}
