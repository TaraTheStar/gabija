# Make it your own

A box's own choices live in `/etc/gabija`, which `gabija update` never
touches. Copy `local.example/` from the release there and edit, then run
`gabija apply`.

- `/etc/gabija/gabija.toml`: settings. Use only some of the recommended
  models, choose a different `default`, change the port, and so on. A few
  recommended models are optional, and are on a box only when it names them
  in `extra_models`.
- `/etc/gabija/engines.toml`: add an engine, or replace one of the channel's
  with a build you want to try.
- `/etc/gabija/models/*.toml`: your own models. One with the same name as a
  channel model replaces it, or, written without a `command`, adjusts it.

When an update drops something these files name, gabija says so and goes on
without it.

## Change one thing about a recommended model

Name it and give only what should differ. This runs the channel's model with a
smaller context, and goes on following the channel for everything else:

```toml
[[serve]]
name    = "qwen4-35b-a3b"
context = 131072
```

## Add a model

```toml
[[fetch]]
dir   = "my-model"
repo  = "some-owner/Some-Model-GGUF"
files = ["*Q4_K_M*.gguf"]

[[serve]]
name    = "my-model"
engine  = "vulkan"
ttl     = 600
context = 32768
command = '''
llama-server
-m /models/my-model/Some-Model-Q4_K_M.gguf
-c ${CONTEXT} -ngl 999 -fa 1
--host 127.0.0.1 --port ${PORT}
'''
```

- `[[fetch]]` downloads from Hugging Face into `dir` under the models
  directory. `files` are patterns; leave it out for the whole repository, and
  add `revision` to hold a download at one commit, and `gb`, its rough size,
  to have it said beforehand. Leave the table out for files you copied in
  yourself.
- `[[serve]]` declares a model clients can ask for by `name`. `command` is
  what runs inside the engine's container, one argument group per line.
  Models are always at `/models`, and `${PORT}` is filled in by llama-swap.
  The command runs without a shell, so give exact file names; `*` is not
  expanded. Optional keys: `ttl` (seconds loaded after the last request),
  `check` (a health-check path), `podman` (extra `podman run` arguments),
  `context` (the context size) and `compact_at` (how full that is, in
  percent, when fintan and ensō condense a conversation). Write `${CONTEXT}`
  in the command where the server takes that size, so the server and the
  configuration gabija hands to clients cannot disagree. A model started with
  `--mmproj` can see, and fintan is told so: people can then send it pictures.

One file can hold several `[[fetch]]` and `[[serve]]` tables, for example two
quants of one model or the same files served by two engines.

## Share what works

To recommend something you have been running locally, move its file from
`/etc/gabija/models/` to `channel/models/` in
[the repository](https://github.com/TaraTheStar/gabija) (and its engine
to `channel/engines.toml`) and release.

To follow a channel other than the built-in one, for example a checkout you
are editing, set `channel = "/path/to/channel"` in `/etc/gabija/gabija.toml`.
