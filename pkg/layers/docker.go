// SPDX-License-Identifier: MIT
// © 2026 Hannes Stauss (scalarion@nimblescape.com)
// Licensed under the MIT License. See LICENSE in the repository root for details.

// The layer docker: Docker Engine with Buildx and Compose inside the
// container (Docker-in-Docker). The engine needs a privileged container, so it
// starts only there; the configuration that uses the image turns it on with
// "privileged": true.

package layers

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/majikmate/devcontainer-core/pkg/debian"
	"github.com/majikmate/devcontainer-core/pkg/devcontainer"
	"github.com/majikmate/devcontainer-core/pkg/layer"
	"github.com/majikmate/devcontainer-core/pkg/state"
	"github.com/majikmate/devcontainer-core/pkg/sys"
)

// The Debian packages of Docker (https://docs.docker.com/engine/install/debian/)
// and the fingerprint of the key that signs them.
const (
	dockerRepository     = "https://download.docker.com/linux/debian"
	dockerKeyFingerprint = "9DC858229FC7DD38854AE2D88D81803C0EBFCD88"
	dockerKeyFile        = "/etc/apt/keyrings/docker.asc"
	dockerSourcesFile    = "/etc/apt/sources.list.d/docker.sources"
)

// The engine in the container.
const (
	// dockerDataRoot is the data folder of the engine; the label mounts a
	// volume of the container there.
	dockerDataRoot     = "/var/lib/docker"
	dockerSocket       = "/var/run/docker.sock"
	dockerLog          = "/var/log/dockerd.log"
	dockerStartLock    = "/var/run/devcon-docker-start.lock"
	dockerStartTimeout = 60 * time.Second
)

// dockerPackages are the Debian packages of the layer: the engine (it brings
// iptables and nftables for the rules of its networks), its command line
// tool with the plugins Buildx and Compose, and containerd.
var dockerPackages = []string{
	"docker-ce", "docker-ce-cli", "containerd.io",
	"docker-buildx-plugin", "docker-compose-plugin",
}

// dockerOff is the message of a container that is not privileged.
const dockerOff = `Docker is installed but does not start: the container does not run in privileged mode. To use Docker, add "privileged": true to .devcontainer/devcontainer.json and rebuild the container.`

// errNotPrivileged is the error of "devcon docker-start" in a container that
// is not privileged.
var errNotPrivileged = errors.New(`the container does not run in privileged mode; to use Docker, add "privileged": true to .devcontainer/devcontainer.json and rebuild the container`)

func init() {
	layer.Register(&layer.Layer{
		Name:    "docker",
		Summary: "Docker Engine with Buildx and Compose in the container (Docker-in-Docker); it starts only in a privileged container",
		Needs:   []string{"user"},
		Metadata: devcontainer.Entry{
			// The data of the engine in a volume of each container: the
			// engine cannot store its images on the overlay file system of the
			// container, and the images stay after a rebuild. Privileged mode
			// is not in the label: only the configurations that use Docker
			// ask for it.
			"mounts": []any{map[string]any{
				"type":   "volume",
				"source": "devcon-docker-${devcontainerId}",
				"target": dockerDataRoot,
			}},
		},
		Start: startDocker,
		Commands: []layer.Command{
			{Name: "docker-start", Summary: "start the Docker engine (root, privileged container)", Run: func([]string) error { return DockerStart() }},
		},
		Install:        installDocker,
		Test:           testDocker,
		PrivilegedTest: testDockerEngine,
	})
}

func installDocker(e *layer.Env) error {
	series, err := debian.InstalledSeries()
	if err != nil {
		return err
	}
	key, err := sys.Get(dockerRepository + "/gpg")
	if err != nil {
		return err
	}
	if err := sys.WriteFile(dockerKeyFile, string(key), 0o644); err != nil {
		return err
	}
	if err := checkDockerKey(dockerKeyFile); err != nil {
		return err
	}
	sources := fmt.Sprintf("Types: deb\nURIs: %s\nSuites: %s\nComponents: stable\nSigned-By: %s\n",
		dockerRepository, series, dockerKeyFile)
	if err := sys.WriteFile(dockerSourcesFile, sources, 0o644); err != nil {
		return err
	}
	// The packages of Docker come with the upgrades of the layer os, and
	// "devcon os-updates" lists their updates like those of Debian.
	if err := debian.AptUpdate(); err != nil {
		return err
	}
	if err := debian.AptInstall(dockerPackages...); err != nil {
		return err
	}
	// The group docker (created by the package docker-ce) may use the socket
	// of the engine.
	if err := sys.Run(nil, "usermod", "--append", "--groups", "docker", state.User()); err != nil {
		return err
	}
	return debian.AptClean()
}

// checkDockerKey checks that the key file holds exactly the key of Docker.
func checkDockerKey(path string) error {
	home, cleanup, err := sys.TempDir()
	if err != nil {
		return err
	}
	defer cleanup()
	out, err := sys.Output("gpg", "--homedir", home, "--show-keys", "--with-colons", path)
	if err != nil {
		return err
	}
	if got := primaryFingerprints(out); len(got) != 1 || got[0] != dockerKeyFingerprint {
		return fmt.Errorf("the key of %s has the fingerprints %s, not %s", dockerRepository, strings.Join(got, " "), dockerKeyFingerprint)
	}
	return nil
}

// primaryFingerprints reads the fingerprints of the primary keys from the
// output of "gpg --show-keys --with-colons": the first "fpr" line after each
// "pub" line (the following "fpr" lines belong to subkeys).
func primaryFingerprints(colons string) []string {
	var result []string
	primary := false
	for _, line := range strings.Split(colons, "\n") {
		fields := strings.Split(line, ":")
		switch {
		case fields[0] == "pub":
			primary = true
		case fields[0] == "fpr" && primary && len(fields) > 9:
			result = append(result, fields[9])
			primary = false
		}
	}
	return result
}

// startDocker is the start step of the layer. In a privileged container it
// starts the engine: docker run: the ENTRYPOINT runs it as root. Dev
// Containers extension and Codespaces: postStartCommand runs it as the
// development user, through sudo. Otherwise it says how to turn Docker on.
func startDocker() error {
	if !privileged() {
		fmt.Println(dockerOff)
		return nil
	}
	var err error
	if sys.IsRoot() {
		err = DockerStart()
	} else {
		err = sys.Run(nil, "sudo", "-n", "devcon", "docker-start")
	}
	if err != nil {
		return fmt.Errorf("the Docker engine did not start: %w", err)
	}
	return nil
}

// DockerStart starts the Docker engine of the container and waits until it
// answers. Needs root and a privileged container.
func DockerStart() error {
	if !sys.IsRoot() {
		return fmt.Errorf("docker-start needs root (sudo devcon docker-start)")
	}
	if !privileged() {
		return errNotPrivileged
	}
	// One start at a time (for example the start step and a user's
	// "sudo devcon docker-start"): the second waits, then finds the engine.
	// Go opens files with O_CLOEXEC, so dockerd does not keep the lock.
	lock, err := os.OpenFile(dockerStartLock, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	if running("dockerd") {
		// It may still be starting, for example after a start step that did
		// not wait long enough.
		if err := waitForDocker(nil); err != nil {
			return err
		}
		fmt.Println("Docker is already running.")
		return nil
	}
	// The engine cannot store images on the overlay file system of the
	// container: its containers would not start. Dev Containers and
	// Codespaces mount the volume of the label there; docker run does not.
	if err := os.MkdirAll(dockerDataRoot, 0o710); err != nil {
		return err
	}
	if onOverlay(dockerDataRoot) {
		return fmt.Errorf("%s is on the file system of the container; Docker needs a volume there (docker run --mount type=volume,target=%s)", dockerDataRoot, dockerDataRoot)
	}
	// A container that starts again keeps the files of its last run: the
	// process IDs in them belong to other processes now.
	_ = os.Remove("/var/run/docker.pid")
	if !running("containerd") {
		_ = os.Remove("/var/run/docker/containerd/containerd.pid")
	}
	if err := nestCgroups(); err != nil {
		return err
	}
	log, err := os.OpenFile(dockerLog, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer log.Close()
	// In a session of its own and without the output of this command, so
	// that the engine keeps running when the command (for example
	// postStartCommand) ends.
	cmd := exec.Command("dockerd")
	cmd.Stdout = log
	cmd.Stderr = log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	if err := waitForDocker(ended); err != nil {
		return err
	}
	fmt.Println("Docker started.")
	return nil
}

// waitForDocker waits until the engine answers, at most dockerStartTimeout.
// ended receives the end of the engine that this command started (nil: the
// engine runs already).
func waitForDocker(ended <-chan error) error {
	deadline := time.Now().Add(dockerStartTimeout)
	for !dockerAnswers() {
		select {
		case err := <-ended:
			return fmt.Errorf("dockerd ended (%v); the end of %s:\n%s", err, dockerLog, lastLines(dockerLog, 10))
		case <-time.After(500 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the engine does not answer after %s; the end of %s:\n%s", dockerStartTimeout, dockerLog, lastLines(dockerLog, 10))
		}
	}
	return nil
}

// overlayfsMagic is the type of the overlay file system in statfs.
const overlayfsMagic = 0x794c7630

// onOverlay reports whether a folder is on an overlay file system.
func onOverlay(path string) bool {
	var fs syscall.Statfs_t
	return syscall.Statfs(path, &fs) == nil && uint64(fs.Type) == overlayfsMagic
}

// capSysAdmin is the number of the capability CAP_SYS_ADMIN.
const capSysAdmin = 21

// privileged reports whether the container runs in privileged mode: its
// bounding set has CAP_SYS_ADMIN, and /proc/sys is writable (Docker mounts it
// read-only in a container that is not privileged). Not "every capability of
// the kernel": a privileged container gets the capabilities of the engine,
// which can be fewer (for example in a container of a cloud service).
func privileged() bool {
	status, err := os.ReadFile("/proc/self/status")
	if err != nil || !hasCapability(string(status), capSysAdmin) {
		return false
	}
	var fs syscall.Statfs_t
	if err := syscall.Statfs("/proc/sys", &fs); err != nil {
		return false
	}
	return fs.Flags&stReadOnly == 0
}

// stReadOnly is the flag ST_RDONLY of statfs: a read-only mount.
const stReadOnly = 0x1

// hasCapability reports whether the line CapBnd of /proc/self/status has the
// capability with this number.
func hasCapability(status string, capability int) bool {
	for _, line := range strings.Split(status, "\n") {
		if value, ok := strings.CutPrefix(line, "CapBnd:"); ok {
			set, err := strconv.ParseUint(strings.TrimSpace(value), 16, 64)
			return err == nil && set&(1<<capability) != 0
		}
	}
	return false
}

// nestCgroups prepares cgroup v2 for the engine, as the script hack/dind of
// Docker does: the processes of the container move from the root group of its
// cgroup namespace to the group /init, so that the root group can pass its
// controllers to the groups of the engine. Only in a private cgroup namespace
// (the default with cgroup v2), whose root group is the group of the
// container; with cgroup v1 and in the cgroup namespace of the host there is
// nothing to do.
func nestCgroups() error {
	const root = "/sys/fs/cgroup"
	controllers, err := os.ReadFile(root + "/cgroup.controllers")
	if err != nil {
		return nil
	}
	self, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return err
	}
	if group := cgroupV2Group(string(self)); group != "/" && group != "/init" {
		return nil
	}
	enable := subtreeControl(string(controllers))
	if enable == "" {
		return nil
	}
	if err := os.MkdirAll(root+"/init", 0o755); err != nil {
		return err
	}
	// A process that starts in the meantime (for example of VS Code) blocks
	// the controllers until it moves too.
	var lastErr error
	for attempt := 0; attempt < 10; attempt++ {
		moveProcesses(root+"/cgroup.procs", root+"/init/cgroup.procs")
		if lastErr = os.WriteFile(root+"/cgroup.subtree_control", []byte(enable), 0o644); lastErr == nil {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("the controllers of the cgroup of the container: %w", lastErr)
}

// cgroupV2Group reads the group of cgroup v2 ("0::<group>") from
// /proc/self/cgroup; empty without one.
func cgroupV2Group(procCgroup string) string {
	for _, line := range strings.Split(procCgroup, "\n") {
		if group, ok := strings.CutPrefix(strings.TrimSpace(line), "0::"); ok {
			return group
		}
	}
	return ""
}

// subtreeControl turns the list of cgroup.controllers ("cpu io memory") into
// the value for cgroup.subtree_control ("+cpu +io +memory").
func subtreeControl(controllers string) string {
	fields := strings.Fields(controllers)
	for i, f := range fields {
		fields[i] = "+" + f
	}
	return strings.Join(fields, " ")
}

// moveProcesses moves each process of one group to another, one process ID
// per write. A process that ended in the meantime is no error.
func moveProcesses(from, to string) {
	procs, err := os.ReadFile(from)
	if err != nil {
		return
	}
	for _, pid := range strings.Fields(string(procs)) {
		_ = os.WriteFile(to, []byte(pid), 0o644)
	}
}

// running reports whether a process with this exact name runs. A process
// that ended but was not reaped yet (state Z) does not count: with docker run,
// the first process of the container is "sleep infinity", which reaps no
// process.
func running(name string) bool {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false
	}
	for _, e := range entries {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		stat, err := os.ReadFile("/proc/" + e.Name() + "/stat")
		if err != nil {
			continue
		}
		if comm, state, ok := processNameState(string(stat)); ok && comm == name && state != "Z" && state != "X" {
			return true
		}
	}
	return false
}

// processNameState reads the name and the state of a process from its
// /proc/<pid>/stat: "14 (dockerd) S 1 ..." gives "dockerd" and "S". The name
// is in parentheses and may contain spaces and parentheses itself.
func processNameState(stat string) (name, state string, ok bool) {
	open := strings.Index(stat, "(")
	end := strings.LastIndex(stat, ")")
	if open < 0 || end < open {
		return "", "", false
	}
	rest := strings.Fields(stat[end+1:])
	if len(rest) == 0 {
		return "", "", false
	}
	return stat[open+1 : end], rest[0], true
}

// dockerAnswers reports whether the engine answers on its socket.
func dockerAnswers() bool {
	client := &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", dockerSocket)
			},
		},
	}
	resp, err := client.Get("http://docker/_ping")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// lastLines returns the last n lines of a file.
func lastLines(path string, n int) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return err.Error()
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// upstreamVersion removes the epoch and the Debian revision from the version
// of a Debian package: "5:29.1.3-1~debian.13~trixie" becomes "29.1.3".
func upstreamVersion(v string) string {
	if i := strings.Index(v, ":"); i >= 0 {
		v = v[i+1:]
	}
	if i := strings.LastIndex(v, "-"); i >= 0 {
		v = v[:i]
	}
	return v
}

// testDocker tests the installation; the engine does not start here, because
// the test container is not privileged (see testDockerEngine).
func testDocker(t *layer.T) {
	for _, c := range []string{"docker", "dockerd", "containerd"} {
		t.HasCommand(c)
	}
	groups := t.Output("groups of the user", "id", "-nG")
	t.Check("user in the group docker", slices.Contains(strings.Fields(groups), "docker"))
	buildx := t.Output("docker buildx", "docker", "buildx", "version")
	compose := t.Output("docker compose", "docker", "compose", "version", "--short")
	if !privileged() {
		out, err := exec.Command("sudo", "-n", "devcon", "docker-start").CombinedOutput()
		t.Check("docker-start refuses a container that is not privileged", err != nil && strings.Contains(string(out), `"privileged": true`))
		t.Check("the engine does not run", !running("dockerd"))
	}
	v, _ := sys.Output("dpkg-query", "-W", "-f", "${Version}", "docker-ce")
	t.Version("docker", upstreamVersion(v))
	v, _ = sys.Output("dpkg-query", "-W", "-f", "${Version}", "containerd.io")
	t.Version("containerd", upstreamVersion(v))
	// "github.com/docker/buildx v0.30.1 9e66234"
	if fields := strings.Fields(buildx); len(fields) >= 2 {
		t.Version("docker-buildx", strings.TrimPrefix(fields[1], "v"))
	}
	t.Version("docker-compose", strings.TrimPrefix(compose, "v"))
}

// dockerTestImage is the image that testDockerEngine builds.
const dockerTestImage = "devcon-docker-test"

// testDockerEngine tests the engine in a privileged container: start, build
// with BuildKit, run, Compose with a network of its own. The image holds only
// devcon (a static program), so the test downloads no image.
func testDockerEngine(t *layer.T) {
	t.Command("engine starts", "sudo", "-n", "devcon", "docker-start")
	server := t.Output("engine answers the user", "docker", "version", "--format", "{{.Server.Version}}")
	t.Check("engine version "+server, server != "")
	dir, cleanup, err := sys.TempDir()
	if err != nil {
		t.Check("temporary folder", false)
		return
	}
	defer cleanup()
	self, err := os.Executable()
	t.Check("path of devcon", err == nil)
	program, err := os.ReadFile(self)
	t.Check("read devcon", err == nil)
	t.Check("build context", os.WriteFile(filepath.Join(dir, "devcon"), program, 0o755) == nil &&
		os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM scratch\nCOPY devcon /devcon\nENTRYPOINT [\"/devcon\"]\n"), 0o644) == nil &&
		os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte("services:\n  app:\n    image: "+dockerTestImage+"\n    command: [\"layers\"]\n"), 0o644) == nil)
	t.OutputIn("image build", dir, "docker", "build", "--quiet", "--tag", dockerTestImage, ".")
	out := t.Output("container runs", "docker", "run", "--rm", dockerTestImage, "layers")
	t.Check("output of the container", strings.Contains(out, "docker"))
	out = t.OutputIn("Compose runs", dir, "docker", "compose", "--project-name", dockerTestImage, "run", "--rm", "--no-TTY", "app")
	t.Check("output of Compose", strings.Contains(out, "docker"))
	t.OutputIn("Compose removes its network", dir, "docker", "compose", "--project-name", dockerTestImage, "down")
	t.Command("image removed", "docker", "image", "rm", dockerTestImage)
}
