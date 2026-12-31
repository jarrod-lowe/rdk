- **Several repositories can share policies, with a new kind, `external-policies`.** The definition names a git repository on github.com and a version, which is a tag such as `v1.2.0`. `rdk fetch` copies the policies from its `rdk/` to `rdk-fetched/<name>/`, which you commit, and lists each value that was added, changed or removed. `rdk apply` uses the copies beside your own policies, and still never uses the network.

  A definition's own value comes first, then a default in your own policies, then a shared one, and then rdk's own. This is for each type of environment by itself. A named entry, such as a size, cannot be replaced: the same name in both is an error. `rdk explain` names the source, its version and the file, and shows which shared values yours are in place of. `rdk-managed/README.md` lists the sources and the shared defaults that you replaced.

  `rdk apply` stops if a copy was edited, or if the version was changed without `rdk fetch`. On a pull request, the pipeline fails if the copies are not what the tag has now, and warns if it cannot read the source, as for a private repository.

  Nothing changes in a project without such a definition, and no bootstrap is needed.
