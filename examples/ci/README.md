# ci: the check of a pull request

CI runs the command you run at your desk. This example has no project of its own: it tests
[../basic](../basic/).

```sh
stend test ../basic --report --parallel 2   # exit code 0: every file passed
ls ../basic/.stend/state/report             # index.html, junit.xml, report.json
stend -C ../basic down -v                   # remove both copies of the stand
```

What to look at:

- The exit code is 1 when a file fails: change an expected status in `../basic/tests/`, run it
  again, and see the failure in `junit.xml`.
- `--parallel 2` spreads the suites over two copies of the stand; the run still ends with one
  `SUITE:` line and one report. Every copy takes the memory of a stand.
- [github-workflow.yml](github-workflow.yml) and [gitlab-ci.yml](gitlab-ci.yml) are the jobs to
  copy, for a project in the root of its repository. They keep the report as an artifact, and
  GitLab shows `junit.xml` in the merge request.
