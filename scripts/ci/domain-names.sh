#!/usr/bin/env bash
set -euo pipefail

root=${1:-$(dirname -- "${BASH_SOURCE[0]}")/../..}
root=$(git -C "$root" rev-parse --show-toplevel)
cd -- "$root"

export LC_ALL=C
git ls-files -z | awk '
  BEGIN {
    RS = "\0"
    code = "([Bb](1[0-2]|[1-9])|[Ww][1-4]|[Ff]1)"
    camel = "(B(1[0-2]|[1-9])|W[1-4]|F[1])"
    issue = "[Ii][Ss][Ss][Uu][Ee]-[BbWwFf][0-9]+"
    path_issue = "(^|[/_.-])" issue "([/_.-]|$)"
    text_issue = "(^|[^[:alnum:]])" issue "([^[:alnum:]]|$)"
  }
  function without_issues(text, pattern) {
    gsub(pattern, "/", text)
    gsub(pattern, "/", text)
    return text
  }
  function has_code(text, words, count, i, word) {
    if (text !~ code) return 0
    count = split(without_issues(text, text_issue), words, /[^[:alnum:]]+/)
    for (i = 1; i <= count; i++) {
      word = words[i]
      if (word ~ ("^" code "$")) return 1
      if (word !~ /^[[:xdigit:]]{4,}$/ && word ~ ("(^" code "|[[:alnum:]]" camel ")($|[A-Z][a-z])")) return 1
    }
    return 0
  }
  {
    path = $0
    if (has_code(path) || without_issues(path, path_issue) ~ ("(^|[/_.-])" code "([/_.-]|$)")) {
      printf "%s: kode rencana pada nama berkas\n", path
      failed = 1
    }
    if (path !~ /\.(go|sql|sh|yml|yaml|proto|md)$/ && path !~ /(^|\/)Dockerfile$/) next

    RS = "\n"
    number = 0
    while ((status = (getline line < path)) > 0) {
      number++
      if (has_code(line)) {
        printf "%s:%d: kode rencana pada isi berkas\n", path, number
        failed = 1
      }
    }
    if (status < 0) {
      printf "%s: gagal membaca berkas\n", path
      failed = 1
    }
    close(path)
    RS = "\0"
  }
  END { exit failed }
'
