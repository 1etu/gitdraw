# AI Studio (fork additions)

Extra features on top of gitdraw, all in the desktop app:

* **Draw with AI** - describe a picture; the model returns a 7x53 grid that is painted on the graph. Use *Refine* to change it, or edit by hand.
* **AI commit messages** - give a short bio and a style; one request writes a pool of messages that is shuffled across all commits. You can edit them before pushing.
* **Timeline** - besides the year, choose a start and end date (or a quarter shortcut such as Jan-Mar). Only days inside the range get commits; the other cells are greyed out. The AI draws on just the active week columns, so a short range gives it a narrower canvas to fill.
* **Min-max commits per day** - the lightest shade gets your minimum, the darkest your maximum, and the two shades between are spread evenly (for example min 3 / max 12 gives 3, 6, 9, 12). The live counter and the preview line show exactly what will be created.
* **Existing repositories** - commits are appended on top of the current branch. History is never rewritten and nothing is force-pushed. If the push is rejected, nothing is overwritten.
* **Files & folders** - pick which files/folders the commits touch.
  * `.md`, `.markdown`, `.rst`, `.log` files: one small marker line is kept at the end.
  * Folders: a hidden `.gitdraw` file inside the folder is updated.
  * Any other existing file (code, `requirements.txt`, ...) is refused on purpose - select its folder instead.
  * Nothing selected: a new `gitdraw.txt` is used, as before.

## AI providers

Any OpenAI-compatible endpoint works (Gemini, Groq, OpenRouter, Ollama, ...). Presets are included but free-tier model names change - copy a current one from your provider's dashboard.
The API key is sent only to the provider you configure. It is saved to disk only if you tick *Remember the key* (plain-text file in your user profile).

## Good to know

* GitHub counts a commit only if it is on the default branch of a non-fork repository and its email matches an address on your GitHub account (`git config --global user.email`).
* GitHub shades each day relative to your own busiest day. If you already have heavy real activity, raise the maximum, and keep it at least about 3x the minimum so the shades stay distinct.
* Commits on one day are spread between 06:00 and 18:00 UTC so they stay on that day in any timezone.

## Tests

`go test ./ai/ ./git/ ./core/` (needs `git`). The tests use a local fake remote and a mock AI server.
