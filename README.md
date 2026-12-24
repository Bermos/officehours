# officehours

Moves your unpushed git commits into normal working hours, all dated before the
moment you push. Commits already inside working hours keep their time.

```console
$ officehours && git push
retry: 3 commit(s) beyond origin/main, dating all before Thu 24 Dec 12:26

  d880270a5  Mon 21 Dec 14:12    Mon 21 Dec 14:12  Add retry to HTTP client
  497284ce3  Mon 21 Dec 22:47 -> Thu 24 Dec 12:05  Fix flaky timeout test
  eb41af17d  Tue 22 Dec 00:31 -> Thu 24 Dec 12:13  Make backoff configurable

done retry: eb41af17d -> 2ba3ea7b2
undo: git update-ref refs/heads/retry refs/officehours/backup/retry
```

## Install

```sh
go install github.com/Bermos/officehours@latest
```

Needs `git` on your `PATH`.

## Usage

```
officehours [flags] [branch]
```

| Command | What it does |
| --- | --- |
| `officehours` | Redate the unpushed commits on the current branch |
| `officehours -n` | Show the plan, change nothing |
| `officehours -i` | Show the plan, change any option and watch it update, then apply |
| `officehours --by 09:15` | Date everything before 09:15, when you'll push |
| `officehours --from 497284c` | Start at this commit, ignoring remotes |
| `officehours --exclude-remote backup` | Don't count `backup` as published |

Run `officehours -h` for all flags, including working hours, days, holidays,
time zone, spacing and signing.

### Interactive mode

`officehours -i` puts the options next to a live preview. `a` applies exactly
the plan on screen, `r` picks new random times and `q` quits without changing
anything. It also shows the equivalent command line.

### Which commits are redated

By default, those your branch has beyond its upstream, or beyond `origin/HEAD`
if it has none. Commits that would be rewritten but are already on a remote stop
the run, because changing them means a force-push. `--force` overrides that.

**Excluding a remote.** Pushing to a personal backup or mirror makes commits look
published. `--exclude-remote <name>` (repeatable) acts as if that remote didn't
exist, both when finding the upstream and when checking what's published. To make
it permanent:

```sh
git config --add officehours.excludeRemote backup
```

The excluded remote still has the old commits, so your next push there needs
`--force-with-lease`.

**Choosing the first commit.** `--from <commit>` takes a short or long hash, or any
other revision such as `HEAD~3`. That commit **is included**, unlike in git's
`A..B`. Nothing is fetched and remotes never stop the run, but you get a warning
if the commits are already on one. Commits merged in from other branches are left
alone.

## What it changes

- Redated commits get the same author and committer date. Content, messages,
  names and emails stay the same.
- Redated commits and everything after them get new hashes. Signatures on them are
  dropped unless you sign again (`--sign`, which follows `commit.gpgsign` by
  default).
- The old tip is kept in `refs/officehours/backup/<branch>`. Only the latest run is
  kept there; older ones are in the reflog.

## License

[MIT](LICENSE)
