<p align="center">
  <img src="docs/static/logo.svg" width="170" alt="gabija logo: a sleeping cat whose tail is a flame">
</p>

<h1 align="center">gabija</h1>

Gabija is the Lithuanian spirit of the hearth fire. She lives in the house,
is fed and banked each night, and in return the fire is still alive in the
morning.

`gabija` tends a local-LLM server on an AMD Strix Halo box (Ryzen AI Max,
128 GB, Debian). It keeps two things in step with a shared list of
recommendations, called the channel:

- the **engines**: container images that run models on the GPU
- the **models**: what is downloaded and how each one is served

It can also install [fintan](https://tarathestar.github.io/fintan/), a private
assistant for the people of one household.

**Documentation: <https://tarathestar.github.io/gabija/>**

## Set up a box

Download the [latest release](https://github.com/TaraTheStar/gabija/releases), unpack it, and run:

```sh
./gabija setup
```

It asks before it changes anything, stops once for a reboot, and says how much
it is about to download. [Set up a box](https://tarathestar.github.io/gabija/setup.html) goes through it.

## Keep it up to date

```sh
gabija update
```

The recommendations are part of the release, so this one step brings new
engine builds, new models and a new default. Nothing updates by itself.

## More

- [Use it](https://tarathestar.github.io/gabija/use.html) from a program, or from ensō on a laptop
- [fintan on the box](https://tarathestar.github.io/gabija/fintan.html): a name of its own, web search, running
  code
- [Make it your own](https://tarathestar.github.io/gabija/own.html): settings, engines and models for one box
- [Remove it](https://tarathestar.github.io/gabija/remove.html)

## Development

`make check` checks the formatting, vets, tests and builds; it needs Go and nothing else.
`make test-root` runs the tests that need root inside a rootless podman user
namespace. `make render` prints what the built-in channel produces.

The documentation is in [`docs/`](docs/). Preview it with
`hugo server --source docs`.

## License

gabija is licensed under the GNU Affero General Public License v3.0 or
later. The full text is in [`LICENSE`](LICENSE). The licences of what
the binary is built from are in `THIRD-PARTY.txt` in a release.
