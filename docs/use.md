# Use it

## From any program

The box serves an OpenAI-compatible API on port 8080:

```sh
KEY=$(gabija key)
curl http://localhost:8080/v1/chat/completions \
  -H "Authorization: Bearer $KEY" -H "Content-Type: application/json" \
  -d '{"model":"default","messages":[{"role":"user","content":"hello"}]}'
```

Point clients at `http://<the box>:8080/v1`, give them the key, and use the
model name `default`. That name always means the channel's current pick, so
clients keep working when the recommendation changes.

A program on the box itself can use `http://localhost:8080/v1`.

## From ensō, on a laptop

[ensō](https://tarathestar.github.io/enso/), the coding agent, runs on your own
machine and uses the box as its model server. The box writes its config for
you:

```sh
ssh -t <the box> 'umask 077; gabija client enso > enso.toml'
mkdir -p ~/.config/enso
scp <the box>:enso.toml ~/.config/enso/config.toml
ssh <the box> rm enso.toml
```

It is two steps because `sudo` asks for your password in the first, and
what it asks would end up in the file if that were on your laptop.

That file holds the box's address, the API key and the context size of the
current default model, so run the command again after an update changes the
default. If your laptop cannot find the box by its host name, set `address`
in `/etc/gabija/gabija.toml` to a name or IP that works and run it again.

## Long conversations

The recommended model runs with a context of 1,000,000 tokens, and ensō and
fintan condense a conversation when it reaches 200,000. Both figures come with
the model, and can be [changed for your box](own.md#change-one-thing-about-a-recommended-model).

A model that has gone ten minutes without a request is unloaded. The next
request loads it again, and reads the whole conversation again from the start, so a long
one takes minutes to answer after a pause.
