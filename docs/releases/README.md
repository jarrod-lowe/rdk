# How to release rdk

For maintainers (DD-25).

1. In the repository on GitHub, open **Actions**, then **Release**, then **Run workflow**.
   Leave the branch at `main`, and leave **Practice run** ticked. Read the summary of the
   run: it shows the version, the notes and any warnings.
2. Run it again without the tick. This publishes the tag and the release, and then installs
   the version and tries it.

## The version

You do not choose it. It is `v<series>.<number>`, such as `v0.2.4`:

- **The series** is in the file [SERIES](SERIES), such as `0.2`.
- **The number** is that of the workflow's run. Each new run has the next one, so the
  practice run and the real run have different versions. A run that you try again keeps its
  own. Numbers of practice runs and failed runs are left out, which does no harm.

Raise the series, in a pull request, when:

- an upgrade needs a bootstrap or an edit of the definitions: `0.2` becomes `0.3`;
- it is time for v1: `1.0`. For v2, Go first needs another path for the module;
- the workflow says that its version is not higher than a tag. GitHub counts the runs from
  1 again if `release.yml` is renamed or replaced.

## The notes

The files `v<series>.md` beside this one are the notes of each series. (v0.1.0 is from before
there were series.) Write one in the pull request that raises the series. Say whether an
upgrade needs a bootstrap or an edit of the definitions, and whether it changes what is
deployed. Put each paragraph on one line, as GitHub keeps the line breaks. Do not name the
exact version, as it is not known yet. Add to the file when a later version of the series
brings something that users should know, and then say which versions lack it, by the last
one that is released: "in versions after v0.2.4".

**Until the first real project exists**, outside rdk's own tests, write no code that helps a
project to migrate, no one-time warnings and no long upgrade notes. The upgrade test stays.
Remove this paragraph when one exists.

The first release of a series has the whole file as its notes, and later ones have a link to
it. GitHub adds a list of the pull requests merged since the last release. Without the file, the
release has only that list and a link to the changes, and the workflow warns.

## If something goes wrong

A published version cannot be changed or taken back. If the last job fails, the version is
published all the same: correct the fault, and make a new release. If the error says to
wait, or only the network failed, use **Re-run failed jobs**.

The workflow can refuse a release that is right, in rare cases: the last release is itself
broken, every golden project needs an edit for the new version, or the commit already has a
tag for a prerelease. Then publish by hand, on GitHub's **Releases** page, as was done for
v0.1.0, after CI is green on that commit. Use the version that the refused run shows in its
summary, so that the versions of later runs are always higher.
