# Set up a box

## Install

On the box, download the
[latest release](https://github.com/TaraTheStar/gabija/releases), with
`checksums.txt` beside it, and run:

```sh
sha256sum --check --ignore-missing checksums.txt
tar -xzf gabija_*_linux_amd64.tar.gz
cd gabija_*_linux_amd64
./gabija setup
```

`setup` asks before it changes anything on the host, and asks for your password
through `sudo`. It is safe to run again at any point.

1. **It checks the kernel.** The GPU needs 6.18 or newer. Debian stable is
   older than that and has a newer one in its backports; `setup` says what to
   run.
2. **It adds kernel boot arguments, and stops for a reboot.** Run
   `gabija setup` again afterwards and it carries on.
3. **It downloads the recommended model,** about 53 GB, and says how much
   before it starts.
4. **It starts the server,** and ends with how to reach it.

It also installs itself as `/usr/local/bin/gabija`, so from then on the command
is just `gabija`, and the directory you unpacked can be deleted. If it is
kept and run again after an update, it says so and changes nothing: an older
gabija does not take the place of a newer one.

## Keep it up to date

```sh
gabija update
```

This installs the latest gabija release, when it is newer than the one on
the box, and applies it. The recommendations
are part of the release, so this one step brings new engine builds, new
models and a new default. If an update also wants something of the host,
such as a new boot argument, it ends by saying to run `gabija setup` again,
and `gabija status` says so too. Models that are no longer recommended stay
on disk until you remove them:

```sh
gabija prune     # lists what is unused and asks before deleting
```

## See how it is

```sh
gabija status
```

That shows what is declared, what is on disk and what is running, and says what
to run when they differ. These are the rest:

| Command | What it does |
|---|---|
| `gabija apply` | Apply the current files without updating (after a local edit) |
| `gabija apply --pull` | Also re-pull engine images, for a tag that is rebuilt in place |
| `gabija key` | Print the API key |
| `gabija logs` | Follow the server log |
| `gabija shell ENGINE` | A throwaway container with the GPU and models attached |
| `gabija render` | Print the config `apply` would install, changing nothing |
