# Remove it

Everything gabija puts on a box belongs to one of four accounts, and each
account keeps what it holds in its own home. Taking a part off is deleting
its account, plus a few files that belong to root.

| Part | Account | Goes with it |
|---|---|---|
| fintan | `fintan` | every conversation, memory and kept file, and the copies made before upgrades |
| fintan's containers | `fintan-containers` | the containers its personas ran code in |
| Web search | `searxng` | its settings |
| The model server | `llama` | every model and engine on the box, and the key |

fintan comes off first, then the model server. To keep the model server
and take off fintan alone, stop after step 2.

## Before you start

- **Nothing here can be undone.** To keep what people said to fintan, make
  [a copy](fintan.md#back-it-up) and move it off the box first.
- **Models can be had again**, by downloading them: about 53 GB for the
  recommended one.
- **Names you changed.** If `/etc/gabija/gabija.toml` gives an account
  another name, use that name wherever its usual one appears below.

## 1. Paste the helper

`userdel` refuses to delete an account whose services are running. This
stops them and then deletes the account and its home. It does nothing for
an account that is not there, so a part you never turned on is skipped.

Paste it into the terminal you will type the rest into. It lasts until
that terminal is closed.

```sh
gone() {
  id "$1" > /dev/null 2>&1 || return 0
  sudo loginctl disable-linger "$1"
  sudo systemctl stop "user@$(id -u "$1")"
  sudo userdel --remove "$1"
}
```

## 2. Take off fintan

Skip this if fintan was never installed.

```sh
sudo systemctl disable --now fintan
sudo systemctl disable --now gabija-reach-cert.timer gabija-reach-address.timer
gone fintan-containers
gone searxng
gone fintan
sudo rm -rf /usr/local/bin/fintan /etc/fintan /usr/local/lib/gabija \
  /etc/tmpfiles.d/fintan-containers.conf /run/fintan-containers \
  /etc/systemd/system/fintan.service /etc/systemd/system/gabija-reach-*
sudo systemctl daemon-reload
```

`systemctl` complains about a unit that does not exist when a part was
never turned on, such as the two timers on a box without `[reach]`. That
is expected; carry on.

## 3. Take off the model server and gabija

A `models_dir` outside `/home/llama` is not in the account's home, so it
is left for you to delete.

```sh
gone llama
sudo rm -rf /usr/local/bin/llama-swap /usr/local/bin/gabija /var/lib/gabija \
  /etc/gabija /etc/default/grub.d/gabija.cfg
sudo update-grub
```

Restart the box afterwards. The kernel boot arguments gabija added stay in
force until it has started again without them.

## 4. See that it is gone

```sh
id llama fintan fintan-containers searxng
ls /usr/local/bin/gabija /usr/local/bin/llama-swap /usr/local/bin/fintan
```

Each line of the answer should say `no such user` or `No such file or
directory`.

## What is left

These were there before gabija, or are outside the box, and are yours to
decide about:

- **The packages `setup` installed:** `podman`, `pipx` and `uidmap`, and the
  kernel from backports if it had you install one.
- **With `[reach]`:** two images in root's podman (`sudo podman images`),
  the rule in the router that forwards the port, and the records and the
  key at the company that holds the domain.
- **On other machines:** the key and the address in each program that used
  the box, ensō's config among them.
