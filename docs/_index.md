# gabija

Tends a local-LLM server on an AMD Strix Halo box, so that its owner does not have to.

Gabija is the Lithuanian spirit of the hearth fire. She lives in the house, is
fed and banked each night, and in return the fire is still alive in the
morning. A cat is one of the forms she takes.

One command sets a box up. One command brings it up to date:

```sh
./gabija setup
gabija update
```

## What you get

- **A model server on your own network,** with an OpenAI-compatible API and a
  key. It starts with the box.
- **Models and engines somebody has already tried** on the same hardware. The
  list is called the channel, and comes with each release.
- **One name that keeps working.** Clients ask for `default`, which is always
  the current recommendation.
- **[fintan](fintan.md), if you want it:** a private assistant for the people
  you live with, used from a browser.

Nothing updates by itself. Models, engines and gabija change when you run a
command, and at no other time.

## What it needs

A Strix Halo machine (Ryzen AI Max) with 128 GB of memory, running Debian, with
room on disk for the recommended model, about 53 GB, and several GB more for
the engine that runs it.

## Where to start

| I want to… | Read |
|---|---|
| Set up a new box | [Set up a box](setup.md) |
| Use the models from a program, or a laptop | [Use it](use.md) |
| Give my household an assistant | [fintan on the box](fintan.md) |
| Run a model or an engine of my own | [Make it your own](own.md) |
| Take it all off again | [Remove it](remove.md) |
| Read the source | [GitHub](https://github.com/TaraTheStar/gabija) |

## Licence

AGPL-3.0-or-later.
