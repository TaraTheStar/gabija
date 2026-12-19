// SPDX-License-Identifier: AGPL-3.0-or-later

package catalog

import "fmt"

// Where the process that starts fintan's containers lives on a box. It is
// fintan's own binary run another way, under an account that holds podman
// and nothing of fintan's.
const (
	ContainersHome     = "/var/lib/fintan-containers"
	ContainersUnit     = "fintan-containers.service"
	ContainersUnitFile = ContainersHome + "/.config/systemd/user/" + ContainersUnit
	// ContainersState is where it keeps the program its containers reach
	// the network through.
	ContainersState = ContainersHome + "/state"
	// ContainersRunDir holds the socket fintan asks on. It cannot be in the
	// account's own session directory, which no other account may enter.
	ContainersRunDir = "/run/fintan-containers"
	ContainersSocket = ContainersRunDir + "/ask"
	// ContainersTmpfiles has that directory made at every boot, before any
	// account's services start.
	ContainersTmpfiles = "/etc/tmpfiles.d/fintan-containers.conf"
)

// RunsContainers reports whether this box is to start containers for
// fintan: it is turned on, fintan is there to ask, and the box has not
// pointed fintan at a process of its own that does.
func (c *Catalog) RunsContainers() bool {
	set := c.Settings
	if !set.FintanContainers || !set.RunsFintan() {
		return false
	}
	_, own := lookup(set.Fintan, "containers", "socket")
	return !own
}

// ContainersImage is the image fintan's containers are made from, which the
// box may name for itself under [fintan.containers].
func ContainersImage(settings map[string]any) string {
	v, _ := lookup(settings, "containers", "image")
	image, _ := v.(string)
	return image
}

// ContainersUnitContent is the service definition. It is a user unit for
// the reason llama-swap's is: the containers are rootless and live in their
// account's session. None of fintan's own unit's confinement is here,
// because podman cannot map users under it; the account holding nothing is
// what stands in its place.
func ContainersUnitContent() string {
	return fmt.Sprintf(`[Unit]
Description=Containers for fintan (managed by gabija)

[Service]
ExecStart=%s containers -config %s -state %s
Restart=on-failure
RestartSec=3

[Install]
WantedBy=default.target
`, FintanBin, FintanConfigFile, ContainersState)
}

// ContainersTmpfilesContent makes the directory of the socket. The account
// that starts containers writes there and everyone may look; who is
// answered is that process's to decide.
func ContainersTmpfilesContent(user string) string {
	return GeneratedHeader + ".\n" + fmt.Sprintf("d %s 0755 %s - -\n", ContainersRunDir, user)
}
