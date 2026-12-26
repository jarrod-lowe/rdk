# How to release rdk

For maintainers. The files beside this one are the notes of each release (DD-25).

1. In a pull request:
   - Write the notes in `docs/releases/<version>.md`, such as `v0.2.0.md`. Say whether the
     version needs a bootstrap or an edit of the definitions, and whether it changes what is
     deployed. Put each paragraph on one line, as GitHub keeps the line breaks.
   - Check that `previousRdk` in `upgrade_test.go` is the last release.
2. Merge it. In the repository on GitHub, open **Actions**, then **Release**, then
   **Run workflow**. Leave the branch at `main`, and give the version.
3. Leave **Do everything except publish** ticked the first time, and read the result.
4. Run it again without the tick. This publishes the tag and the release, and then installs
   the version and tries it.
5. In the next pull request, set `previousRdk` to the new release, and empty
   `notReadByThePreviousRdk` and `acceptedChanges`.

A published version cannot be changed or taken back. If the last job fails, the version is
published all the same: correct the fault, and release the next one. If the error says to
wait, or only the network failed, use **Re-run failed jobs**.

The workflow can refuse a release that is right, in rare cases: the last release is itself
broken, every golden project needs an edit for the new version, or the commit already has a
tag for a prerelease. Then publish by hand, on GitHub's **Releases** page, as was done for
v0.1.0, after CI is green on that commit.
