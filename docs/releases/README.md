# How to release rdk

For maintainers (DD-25).

1. In the repository on GitHub, open **Actions**, then **Release**, then **Run workflow**.
   Leave the branch at `main`, and leave **Practice run** ticked. Read the summary of the
   run: it shows the version, the notes and any warnings.
2. Run it again without the tick. This publishes the tag and the release, and then installs
   the version and tries it.

You can merge pull requests while it runs. It releases the commit that `main` was at when you
started it, which is the one that it tests, and the rest is for the next release. Only a merge that
changes `.github/workflows` stops it, as GitHub does not let a workflow release a commit whose workflows
are not those of `main`. Then nothing is published: start it again.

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

Each change that users should know of has a small file of its own, so that pull requests do
not conflict. Add it in the pull request of the change, as `v<series>/<short-name>.md`,
in small letters, digits and `-`:

- **Name it `upgrade-<short-name>.md`** if a person has to do something when upgrading: a
  bootstrap, an edit or a command. The text says what.
- Write one item of a list, which starts with `- **`, in the style of the others. Say whether it
  changes what is deployed. Put each paragraph on one line, as GitHub keeps the line breaks.
- Do not name the version: it is not known yet, and the release says it.
- You can correct a file. Once it is released, that changes no release, and it is not to be
  renamed or deleted. (A file `0-until-…` has the notes of the releases until that one, and is in
  no later release.)

A change that users do not notice needs no file.

A release has the files that were added since the last one, whatever their series: **first those
named `upgrade-`, and then all others. Each group is in the order in which `main` got the
files, the oldest first**, and by name within one pull request. A link to the changes and GitHub's
list of the merged pull requests follow. Without a file there is only that, and the workflow warns.
A practice run shows the text just as it will be published, but for the version.

**Until the first real project exists**, outside rdk's own tests, write no code that helps a
project to migrate, no one-time warnings and no long upgrade notes. The upgrade test stays.
Remove this paragraph when one exists.

## If something goes wrong

A published version cannot be changed or taken back. If the last job fails, the version is
published all the same: correct the fault, and make a new release. If the error says to
wait, or only the network failed, use **Re-run failed jobs**.

The workflow can refuse a release that is right, in rare cases: the last release is itself
broken, every golden project needs an edit for the new version, or the commit already has a
tag for a prerelease. Then publish by hand, on GitHub's **Releases** page, as was done for
v0.1.0, after CI is green on that commit. Use the version that the refused run shows in its
summary, so that the versions of later runs are always higher.
