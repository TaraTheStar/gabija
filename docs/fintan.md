# fintan on the box

[fintan](https://tarathestar.github.io/fintan/) is an assistant for the people
of one household, used from a browser. gabija can install it on the box and
point it at the model server. To have it, say so in `/etc/gabija/gabija.toml`:

```toml
install_fintan = true
```

`gabija apply` then installs it under an account of its own, writes
`/etc/fintan/fintan.toml` and starts it. `gabija update` upgrades it, to the
release that goes with the new gabija. Its data is copied to
`/var/lib/fintan/backups` first, and the newest three copies are kept.

To run a build of your own in place of the release, copy it to the box and
name it with `fintan_binary = "/opt/fintan/fintan"`. Replacing the file and
applying again upgrades it.

Taking the line out leaves fintan running as it is, with its certificate
renewed and its search and containers still there. To take fintan off the
box, see [Remove it](remove.md).

## Give it a name

Until the box has a name and a certificate, fintan serves only the box
itself, and gabija gives out no link to join it: a passkey works only at
the address it was made for, so one made now would stop working the day
the box gets its name. To try fintan before then, `gabija setup-link`
prints a link, and this, run on another machine and left running, lets
that machine open it:

```sh
ssh -L 8377:localhost:8377 <the box>
```

For the real thing the household needs a domain. Add to the end of
`gabija.toml` the name people will type and where the domain's records are
kept:

```toml
[reach]
name = "box.example.org"
dns  = "porkbun"
```

Then give gabija the keys that company issues for its API, in
`/etc/gabija/reach.env`, bare and one to a line:

```
PORKBUN_API_KEY=pk1_...
PORKBUN_SECRET_API_KEY=sk1_...
```

A name does not always show where its domain begins. With more than one
part in front of the domain, or a domain whose ending has two parts, say
which domain is yours:

```toml
[reach]
name   = "box.home.example.org"   # or box.example.co.uk
dns    = "porkbun"
domain = "example.org"            # or example.co.uk
```

`apply` asks for it when it cannot tell. The one case it cannot notice is a
name that is itself a domain with a two-part ending, such as
`example.co.uk`: give `domain` there too.

At Porkbun, API access is switched on per domain. `gabija apply` then:

- gets a certificate for the name and renews it on a timer;
- points the name at the home connection and checks it every five minutes;
- picks a high port for the box, once. The port is part of the address,
  as in `https://box.example.org:24680`: the sign-in page faces the
  internet, and 443 is where every scanner looks first. To choose it
  yourself, set `port` under `[reach]`;
- starts fintan under the name and ends with the link for its first
  person, who becomes its operator and invites the others from the page.

One step is yours: in the router's settings, forward that TCP port to the
box. `apply` prints the exact rule. gabija does not ask the router to open
it, because that would mean leaving UPnP on, which lets any device in the
house open ports of its own. `gabija status` shows the state of each part.

Moving a box that already has people to another name locks them all out,
so `apply` refuses before changing anything and names the way through:
`gabija apply --start-over` keeps a copy of fintan's data and begins again
with nobody in it. That copy is kept until you delete it.

## Let people in

`gabija setup-link` prints the link for the first person, who becomes the
operator and invites the others from fintan's **People** page. What they find
there is described in [fintan's own
documentation](https://tarathestar.github.io/fintan/using.html).

## Web search

fintan's personas can read a page they are given the address of. To let
them search the web as well, turn on a search service of the box's own:

```toml
searxng = true
```

`gabija apply` then runs SearXNG under an account of its own, reachable
from the box only, and tells fintan where it is. What people search for
goes out to search engines from your house's address, which is why it is
yours to turn on.

## Running code

fintan can run code for people, always inside a container. To allow it:

```toml
fintan_containers = true
```

`gabija apply` then starts the containers under one more account,
`fintan-containers`, which holds nothing of fintan's: not what people have
said, and not the model server's key. Turning it on gives it to nobody;
you choose who on fintan's People page. `gabija logs containers` follows
its log.

People can keep files between conversations, and those are in that
account. They are not in the copies made before an upgrade, and turning
the setting off leaves them where they are.

## Back it up

The copies made before an upgrade are on the same disk, so they are no help when
that is what fails. To keep one somewhere else:

```sh
sudo systemctl stop fintan
sudo tar -C /var/lib/fintan/data -czpf fintan-backup.tar.gz .
sudo systemctl start fintan
```

Keep it as safe as the box. What is in it, what is not, and how to restore one
is in [fintan's documentation](https://tarathestar.github.io/fintan/care.html).

## Pictures

Where the model is started with a vision projector (`--mmproj`), as the
recommended ones are, gabija tells fintan it can see, and people can send it
pictures. To turn that off for the default model, set `images = false` under
`[fintan.model]`.

## Settings of your own

gabija rewrites fintan's configuration on every apply. Settings of your own
go under `[fintan]` at the end of `gabija.toml`, written as fintan's own
configuration would have them, and win over what gabija works out:

```toml
# The model server is on another machine.
[fintan.model]
endpoint     = "http://halo.internal.example:8080/v1"
api_key_file = "/etc/fintan/halo.key"

# Start conversations on another of the models this box serves. The box's
# default is then one of those people can choose instead.
#[fintan.model]
#model = "qwen4-35b-a3b-heretic"

# Serve a name with a certificate you keep current yourself, in place of
# [reach].
[fintan.server]
origin = "https://fintan.example.org"
cert   = "/etc/fintan/fullchain.pem"
key    = "/etc/fintan/privkey.pem"
```

`gabija render fintan` prints the file apply would write, and
`gabija logs fintan` follows its log.
