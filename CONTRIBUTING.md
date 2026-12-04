# Contributing to Calliope

## Checks

CI is the only build and the only test run: push the branch and read the gate and build lanes (`repo_ci_await`, `repo_ci_logs`). `gofmt` is the one local check. The gate also fails changed lines that no test executes, so land a change with its test.

Pull template updates with `copier update` (3-way merged against local edits).
