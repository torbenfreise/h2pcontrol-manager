# Attribution

The code in this repository is derived from the h2pcontrol v1 manager written by
Tijmen H. Hilgenkamp, at https://github.com/dyknapp/H2pControl commit
`2973592be79f907a29c8320ea05c796dd72e0092` (2025-06-10).

The first commit is derived from that repository's `manager/` directory, wit
(`proto/`, `services/`, `pypiserver.nix`,
`test_zip.zip`, `h2pcontrol.manager`, `h2pcontrol_manager`) removed and with `.gitignore`,
`Dockerfile` and `README.md` added. 

Commit `2b1d271` adds `cmd/`, derived from the same repository's `client/cmd`
directory, with `compile.go`, `h2pcontrol.go`, `init.go`, `run.go` and `viper.go`
removed, `start.go` added, `root.go` rewritten, and `fetch.go` rewritten as
`list.go`.

Everything else in this repository is the work of the commit author.



## Seeing the diff

For the manager server:

```sh
git diff -M 0266e25 HEAD -- . ':!go.sum' ':!pb'
```

For the CLI client:
```sh
git clone https://github.com/dyknapp/H2pControl /tmp/v1 && git -C /tmp/v1 checkout 2973592
diff -ru /tmp/v1/client/cmd ./cmd
```
