#!/usr/bin/env bash
# Versioning and releasing of stend. The Makefile is a thin wrapper over the
# subcommands below; everything that needs more than a line of shell lives here,
# where it can be read without make's escaping.
#
# Reads VERSION, FORCE, ORIGIN and BRANCH from the environment — the Makefile
# passes them through, so `make release VERSION=v0.2.0` and
# `VERSION=v0.2.0 scripts/release.sh release` behave the same.
#
# A release is a vX.Y.Z tag pushed to ORIGIN. It runs
# .github/workflows/release.yml, which publishes the image
# ghcr.io/assanoff/stend:X.Y.Z (and X.Y, latest) for amd64 and arm64. The
# binary needs no release step: go install github.com/assanoff/stend/cmd/stend@vX.Y.Z.
set -euo pipefail

cd "$(dirname "$0")/.."

ORIGIN=${ORIGIN:-origin}
BRANCH=${BRANCH:-master}
VERSION=${VERSION:-}
FORCE=${FORCE:-}

REPO=github.com/assanoff/stend
IMAGE=ghcr.io/assanoff/stend

die() {
	echo "$@" >&2
	exit 1
}

# latest prints the newest release tag as a bare vX.Y.Z, or nothing at all
# before the first release. Prereleases and build suffixes are filtered out so
# they never become the base of the next version.
# `|| true` because no matching tag is the unreleased case, not an error —
# grep's empty-result exit status would end the script under -e.
latest() {
	git tag --list 'v*' | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' | sort -V | tail -n1 || true
}

# split sets MAJ, MIN and PAT from a vX.Y.Z string.
split() {
	local v=${1#v} rest
	MAJ=${v%%.*}
	rest=${v#*.}
	MIN=${rest%%.*}
	PAT=${rest##*.}
}

# next echoes the version one $2 step (patch|minor|major) above $1.
next() {
	split "$1"
	case "$2" in
	patch) echo "v$MAJ.$MIN.$((PAT + 1))" ;;
	minor) echo "v$MAJ.$((MIN + 1)).0" ;;
	major) echo "v$((MAJ + 1)).0.0" ;;
	esac
}

# commits_since lists the commits since the tag $1.
commits_since() {
	git log --oneline "$1"..HEAD
}

# ------------------------------------------------------------------ the checks

# A release is cut from the committed tree, so the tag points at exactly what
# was verified — not at a working copy nobody else will ever see.
check_clean() {
	[ -z "$(git status --porcelain)" ] || {
		echo "working tree is dirty — commit (or stash) changes before releasing" >&2
		git status --short >&2
		exit 1
	}
}

# check_pushed refuses to tag a commit that is not on ORIGIN/BRANCH yet: pushing
# the tag would publish an image of a commit no branch has. It reads the
# remote-tracking branch as of the last fetch or push and fetches nothing.
check_pushed() {
	git rev-parse -q --verify "refs/remotes/$ORIGIN/$BRANCH" >/dev/null ||
		die "ERROR: no $ORIGIN/$BRANCH to release from (BRANCH=<branch> for another one)"
	git merge-base --is-ancestor HEAD "$ORIGIN/$BRANCH" || {
		echo "ERROR: HEAD $(git rev-parse --short HEAD) is not on $ORIGIN/$BRANCH" >&2
		die "       push it first: git push $ORIGIN $BRANCH"
	}
}

# check_version enforces that a hand-picked VERSION is exactly one increment
# above the latest tag — a patch, minor, or major step. That rejects a version
# lower than, equal to, or skipping ahead of the current one.
check_version() {
	[ -n "$VERSION" ] ||
		die "usage: make release VERSION=vX.Y.Z (or: make release-auto, make release-patch)"
	echo "$VERSION" | grep -qE '^v[0-9]+\.[0-9]+\.[0-9]+$' ||
		die "VERSION must be vX.Y.Z (no prerelease/build suffix): got $VERSION"

	local cur np nm nj
	cur=$(latest)
	if [ -z "$cur" ]; then
		echo ">> first release ($VERSION); no prior tag to compare against"
	else
		np=$(next "$cur" patch)
		nm=$(next "$cur" minor)
		nj=$(next "$cur" major)
		case "$VERSION" in
		"$np" | "$nm" | "$nj") echo ">> $VERSION is exactly one step above $cur" ;;
		*)
			echo "ERROR: $VERSION must be exactly one step above $cur" >&2
			die "       allowed: $np (patch) | $nm (minor) | $nj (major)"
			;;
		esac
	fi

	! git rev-parse -q --verify "refs/tags/$VERSION" >/dev/null ||
		die "ERROR: tag $VERSION already exists"

	# From v2 on, `go install …@v2.x.y` needs the major version in the module path.
	split "$VERSION"
	if [ "$MAJ" -ge 2 ]; then
		local have
		have=$(sed -n 's/^module[[:space:]]*//p' go.mod)
		case "$have" in
		*"/v$MAJ") echo ">> module path $have carries the v$MAJ suffix" ;;
		*)
			echo "ERROR: v$MAJ requires the module path to end in /v$MAJ — go.mod says $have" >&2
			die "       edit go.mod to 'module $have/v$MAJ', fix the imports, commit, then release"
			;;
		esac
	fi
}

# check_changes refuses to spend a version on a tree that has not changed since
# the last release. Override with FORCE=1 to re-release the same tree.
check_changes() {
	local cur
	cur=$(latest)
	if [ -n "$cur" ] && [ -z "$(commits_since "$cur")" ]; then
		if [ -n "$FORCE" ]; then
			echo ">> no changes since $cur (FORCE=1, continuing)"
		else
			echo "ERROR: nothing changed since $cur — nothing to release" >&2
			die "       (FORCE=1 to release anyway)"
		fi
	fi
}

# verify runs on the tree about to be tagged what CI runs
# (.github/workflows/ci.yml): the generated templ code is up to date, vet, the
# tests and the linter.
verify() {
	echo ">> verifying $VERSION: what CI checks"
	make --no-print-directory generate-templ
	[ -z "$(git status --porcelain)" ] || {
		echo "ERROR: the generated templ code is out of date — commit it, then release" >&2
		git status --short >&2
		exit 1
	}
	go vet ./...
	go test -race ./...
	make --no-print-directory lint
}

# ------------------------------------------------------------------- reporting

cmd_version() {
	local v
	v=$(latest)
	echo "${v:-(unreleased)}"
}

cmd_changes() {
	local cur
	cur=$(latest)
	if [ -z "$cur" ]; then
		echo ">> no release yet; all commits:"
		git log --oneline
	else
		echo ">> commits since $cur:"
		commits_since "$cur"
	fi
}

# cmd_suggest reads the conventional-commit messages since the last tag and
# names the step they call for: a `!` marker or BREAKING CHANGE is breaking,
# `feat:` is a feature, anything else is a fix. Types are case-insensitive, as
# the spec has them. Below v1 a breaking change becomes a minor bump, which is
# what semver reserves the 0.x line for.
cmd_suggest() {
	local cur log
	cur=$(latest)
	[ -n "$cur" ] || {
		echo "v0.1.0"
		return
	}
	log=$(git log --format='%s%n%b' "$cur"..HEAD)
	[ -n "$log" ] || {
		echo "$cur (no changes)"
		return
	}
	split "$cur"
	if grep -qiE '^[a-z]+(\(.+\))?!:' <<<"$log" || grep -qE '^BREAKING[ -]CHANGE' <<<"$log"; then
		if [ "$MAJ" = 0 ]; then next "$cur" minor; else next "$cur" major; fi
	elif grep -qiE '^feat(\(.+\))?:' <<<"$log"; then
		next "$cur" minor
	else
		next "$cur" patch
	fi
}

# ------------------------------------------------------------------- releasing

cmd_release() {
	check_clean
	check_pushed
	check_version
	check_changes
	verify
	echo ">> tagging $VERSION"
	git tag -a "$VERSION" -m "stend $VERSION"
	echo ">> pushing $VERSION"
	git push "$ORIGIN" "$VERSION"
	echo ">> released $VERSION; the release workflow publishes $IMAGE:${VERSION#v}"
	echo "   https://$REPO/actions/workflows/release.yml"
	echo "   go install $REPO/cmd/stend@$VERSION"
}

# cmd_auto releases the version the commit messages call for.
cmd_auto() {
	check_clean
	local v
	v=$(cmd_suggest)
	case "$v" in
	*"no changes"*) die "nothing changed since the last release" ;;
	esac
	echo ">> commits since the last tag suggest $v"
	VERSION=$v
	cmd_release
}

# cmd_bump releases the next patch, minor or major version — for when the
# commit messages are not the story: a patch that fixes what a `feat:` commit
# broke before anyone installed it, say.
cmd_bump() {
	check_clean
	local kind=$1 cur v
	cur=$(latest)
	if [ -z "$cur" ]; then
		case "$kind" in
		patch) v=v0.0.1 ;;
		minor) v=v0.1.0 ;;
		major) v=v1.0.0 ;;
		esac
	else
		v=$(next "$cur" "$kind")
	fi
	VERSION=$v
	cmd_release
}

case "${1:-}" in
check-clean) check_clean ;;
check-pushed) check_pushed ;;
check-version) check_version ;;
check-changes) check_changes ;;
version) cmd_version ;;
changes) cmd_changes ;;
suggest) cmd_suggest ;;
release) cmd_release ;;
auto) cmd_auto ;;
bump)
	case "${2:-}" in
	patch | minor | major) cmd_bump "$2" ;;
	*) die "bump needs patch|minor|major" ;;
	esac
	;;
*) die "usage: $0 {version|changes|suggest|release|auto|bump <patch|minor|major>|check-*}" ;;
esac
