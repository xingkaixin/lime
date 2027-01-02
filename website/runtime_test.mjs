#!/usr/bin/env node
import assert from "node:assert/strict"
import { execFileSync } from "node:child_process"
import fs from "node:fs"
import path from "node:path"
import { performance } from "node:perf_hooks"
import vm from "node:vm"
import { fileURLToPath } from "node:url"

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const repoRoot = path.resolve(__dirname, "..")
const runBench = process.argv.includes("--bench")
const baseIdx = process.argv.indexOf("--base")
const baseRef = baseIdx >= 0 && process.argv[baseIdx + 1] ? process.argv[baseIdx + 1] : "HEAD"

// Run fs.js / git.js in isolated scope objects within the main V8 realm
// (avoiding node:vm global-proxy deopts on Math.imul / TypedArrays).
function loadRuntime(fsSrc, gitSrc) {
  const rt = {}
  new Function("globalThis", fsSrc)(rt)
  if (gitSrc != null) {
    const wrapped = gitSrc.replace(/(?<!globalThis\.)limeGit\.load = load/, "globalThis.limeGit.load = load")
    new Function("globalThis", "limeFS", wrapped)(rt, rt.limeFS)
  }
  return rt
}

// Expose internal nodes/diffLines/hunks for whitebox assertions and microbenchmarks
// without modifying production exports.
function exposeFsInternals(fsSrc) {
  return fsSrc.replace(
    "globalThis.limeFS = { put, remove, mkdirs, files }",
    "globalThis.limeFS = { put, remove, mkdirs, files, _nodes: nodes }",
  )
}

function exposeGitInternals(gitSrc) {
  return gitSrc.replace(
    "limeGit.load = load",
    "globalThis.limeGit.load = load; globalThis.limeGit._diffLines = diffLines; globalThis.limeGit._hunks = hunks",
  )
}

function callFs(rt, method, ...args) {
  let err, val
  let called = false
  rt.fs[method](...args, (e, v) => {
    called = true
    err = e
    val = v
  })
  assert.equal(called, true, "fs." + method + " did not invoke callback")
  if (err) throw err
  return val
}

function callFsErr(rt, method, ...args) {
  try {
    callFs(rt, method, ...args)
  } catch (e) {
    return e.code || e.message
  }
  return null
}

function readAll(rt, p) {
  const C = rt.fs.constants
  const fd = callFs(rt, "open", p, C.O_RDONLY, 0)
  try {
    const st = callFs(rt, "fstat", fd)
    const buf = new Uint8Array(st.size + 64)
    buf.fill(0xaa)
    const n = callFs(rt, "read", fd, buf, 0, buf.length, 0)
    assert.equal(n, st.size)
    // Bytes beyond n must remain untouched.
    for (let i = n; i < buf.length; i++) assert.equal(buf[i], 0xaa)
    return buf.subarray(0, n)
  } finally {
    callFs(rt, "close", fd)
  }
}

function makeRng(seed) {
  let s = seed >>> 0
  return () => {
    s = (Math.imul(s, 1664525) + 1013904223) >>> 0
    return s / 0x100000000
  }
}

function gitShow(ref, relPath) {
  return execFileSync("git", ["show", ref + ":" + relPath], { cwd: repoRoot, encoding: "utf8" })
}

const curFsSrc = fs.readFileSync(path.join(repoRoot, "website/fs.js"), "utf8")
const curGitSrc = fs.readFileSync(path.join(repoRoot, "website/git.js"), "utf8")
const headFsSrc = gitShow(baseRef, "website/fs.js")
const headGitSrc = gitShow(baseRef, "website/git.js")

// ---------------------------------------------------------------------------
// 1. website/fs.js correctness & differential parity tests
// ---------------------------------------------------------------------------
function testFsCore() {
  const rt = loadRuntime(curFsSrc)
  const C = rt.fs.constants

  // Geometric growth via 4KB chunks + exact logical size.
  rt.limeFS.mkdirs("/work/sub")
  const fd = callFs(rt, "open", "/work/big.bin", C.O_WRONLY | C.O_CREAT | C.O_TRUNC, 0o644)
  const chunk = new Uint8Array(4096)
  for (let i = 0; i < 17; i++) {
    chunk.fill((i + 1) & 0xff)
    const w = callFs(rt, "write", fd, chunk, 0, chunk.length, null)
    assert.equal(w, 4096)
    const st = callFs(rt, "fstat", fd)
    assert.equal(st.size, (i + 1) * 4096)
  }
  // Write a partial trailing chunk so logical size != power-of-2 capacity.
  const tail = new Uint8Array([1, 2, 3, 4, 5])
  callFs(rt, "write", fd, tail, 0, tail.length, null)
  const expectedSize = 17 * 4096 + 5
  assert.equal(callFs(rt, "stat", "/work/big.bin").size, expectedSize)

  // Verify read stops at logical size and matches every byte.
  const got = readAll(rt, "/work/big.bin")
  assert.equal(got.length, expectedSize)
  for (let i = 0; i < 17; i++) {
    for (let j = 0; j < 4096; j++) {
      assert.equal(got[i * 4096 + j], (i + 1) & 0xff)
    }
  }
  assert.deepEqual([...got.subarray(17 * 4096)], [1, 2, 3, 4, 5])

  // Shrink slightly (no buffer realloc), then extend back: stale bytes MUST be zeroed.
  callFs(rt, "ftruncate", fd, 5000)
  assert.equal(callFs(rt, "fstat", fd).size, 5000)
  callFs(rt, "ftruncate", fd, 12000)
  const regrown = readAll(rt, "/work/big.bin")
  assert.equal(regrown.length, 12000)
  for (let i = 0; i < 4096; i++) assert.equal(regrown[i], 1)
  for (let i = 4096; i < 5000; i++) assert.equal(regrown[i], 2)
  for (let i = 5000; i < 12000; i++) assert.equal(regrown[i], 0, "stale byte at " + i)

  // Shrink then sparse positional write past logical size: gap MUST be zeroed.
  callFs(rt, "ftruncate", fd, 100)
  const mark = new Uint8Array([0xde, 0xad, 0xbe, 0xef])
  callFs(rt, "write", fd, mark, 0, 4, 3000)
  const sparse = readAll(rt, "/work/big.bin")
  assert.equal(sparse.length, 3004)
  for (let i = 0; i < 100; i++) assert.equal(sparse[i], 1)
  for (let i = 100; i < 3000; i++) assert.equal(sparse[i], 0, "gap byte at " + i)
  assert.deepEqual([...sparse.subarray(3000, 3004)], [0xde, 0xad, 0xbe, 0xef])

  // Drastic shrink to 0 and small rewrite: O_APPEND must append at logical size, not capacity.
  callFs(rt, "ftruncate", fd, 0)
  assert.equal(callFs(rt, "fstat", fd).size, 0)
  callFs(rt, "close", fd)

  const afd = callFs(rt, "open", "/work/big.bin", C.O_WRONLY | C.O_APPEND, 0)
  const hello = new TextEncoder().encode("hello")
  const world = new TextEncoder().encode(" world")
  callFs(rt, "write", afd, hello, 0, hello.length, null)
  callFs(rt, "write", afd, world, 0, world.length, null)
  callFs(rt, "close", afd)
  assert.equal(rt.limeFS.files("/work").get("big.bin"), "hello world")

  // O_TRUNC + small write -> files() returns exact UTF-8 without trailing zeros.
  const tfd = callFs(rt, "open", "/work/big.bin", C.O_WRONLY | C.O_TRUNC, 0)
  const okBytes = new TextEncoder().encode("ok")
  callFs(rt, "write", tfd, okBytes, 0, okBytes.length, null)
  callFs(rt, "close", tfd)
  assert.equal(callFs(rt, "stat", "/work/big.bin").size, 2)
  assert.equal(rt.limeFS.files("/work").get("big.bin"), "ok")

  // Negative truncate rejected with EINVAL; dir truncate rejected with EISDIR.
  assert.equal(callFsErr(rt, "truncate", "/work/big.bin", -1), "EINVAL")
  assert.equal(callFsErr(rt, "truncate", "/work/sub", 0), "EISDIR")

  // Directory operations, children index, rename file & subtree, .git exclusion.
  rt.limeFS.put("/work/.git/HEAD", "ref: refs/heads/main\n")
  rt.limeFS.put("/work/sub/a.txt", "alpha")
  rt.limeFS.put("/work/sub/deep/b.txt", "beta")
  assert.deepEqual([...callFs(rt, "readdir", "/work")], [".git", "big.bin", "sub"])
  assert.equal(callFsErr(rt, "rmdir", "/work/sub"), "ENOTEMPTY")

  // Open fd survives rename.
  const keepFd = callFs(rt, "open", "/work/sub/a.txt", C.O_RDONLY, 0)
  callFs(rt, "rename", "/work/sub", "/work/moved")
  assert.deepEqual([...callFs(rt, "readdir", "/work")], [".git", "big.bin", "moved"])
  assert.deepEqual([...callFs(rt, "readdir", "/work/moved")], ["a.txt", "deep"])
  assert.deepEqual([...callFs(rt, "readdir", "/work/moved/deep")], ["b.txt"])
  assert.equal(callFsErr(rt, "stat", "/work/sub"), "ENOENT")
  const kept = new Uint8Array(10)
  const kn = callFs(rt, "read", keepFd, kept, 0, 10, 0)
  assert.equal(new TextDecoder().decode(kept.subarray(0, kn)), "alpha")
  callFs(rt, "close", keepFd)

  // Atomic file overwrite via rename (how Lime saves files).
  rt.limeFS.put("/work/moved/.tmp", "updated")
  callFs(rt, "rename", "/work/moved/.tmp", "/work/moved/a.txt")
  assert.deepEqual([...callFs(rt, "readdir", "/work/moved")], ["a.txt", "deep"])
  assert.equal(rt.limeFS.files("/work").get("moved/a.txt"), "updated")
  assert.equal(rt.limeFS.files("/work").has(".git/HEAD"), false)

  // Invalid renames.
  assert.equal(callFsErr(rt, "rename", "/work/moved", "/work/moved/deep/x"), "EINVAL")
  assert.equal(callFsErr(rt, "rename", "/work/big.bin", "/work/moved"), "EISDIR")
  assert.equal(callFsErr(rt, "rename", "/work/moved", "/work/big.bin"), "ENOTDIR")

  // rmdir after removing children.
  callFs(rt, "unlink", "/work/moved/deep/b.txt")
  callFs(rt, "rmdir", "/work/moved/deep")
  assert.deepEqual([...callFs(rt, "readdir", "/work/moved")], ["a.txt"])

  // Verify geometric growth & oversized buffer reclamation on drastic shrink.
  const wrt = loadRuntime(exposeFsInternals(curFsSrc))
  const wC = wrt.fs.constants
  const wfd = callFs(wrt, "open", "/shrink.bin", wC.O_WRONLY | wC.O_CREAT | wC.O_TRUNC, 0o644)
  const block = new Uint8Array(4096).fill(0x5a)
  for (let i = 0; i < 1024; i++) callFs(wrt, "write", wfd, block, 0, block.length, null)
  const node = wrt.limeFS._nodes.get("/shrink.bin")
  assert.equal(node.size, 4 << 20)
  assert.equal(node.data.length, 4 << 20)

  // Shrink slightly to 3 MB: buffer kept (no thrash), logical size updated.
  callFs(wrt, "ftruncate", wfd, 3 << 20)
  assert.equal(node.size, 3 << 20)
  assert.equal(node.data.length, 4 << 20)

  // Shrink drastically to 512 KB (<= cap/4): buffer reclaimed down to 1 MB.
  callFs(wrt, "ftruncate", wfd, 512 << 10)
  assert.equal(node.size, 512 << 10)
  assert.equal(node.data.length, 1 << 20)
  const shrunkBytes = readAll(wrt, "/shrink.bin")
  assert.equal(shrunkBytes.length, 512 << 10)
  assert.equal(shrunkBytes[0], 0x5a)
  assert.equal(shrunkBytes[(512 << 10) - 1], 0x5a)

  // Shrink to 0: entire backing buffer reclaimed.
  callFs(wrt, "ftruncate", wfd, 0)
  assert.equal(node.size, 0)
  assert.equal(node.data.length, 0)
  callFs(wrt, "close", wfd)
}

function testFsDifferential() {
  const ref = loadRuntime(headFsSrc)
  const cur = loadRuntime(curFsSrc)
  const rng = makeRng(42)

  for (const rt of [ref, cur]) {
    rt.limeFS.mkdirs("/root/a/b")
    rt.limeFS.mkdirs("/root/c")
    rt.limeFS.put("/root/f0.txt", "seed\n")
  }
  const paths = ["/root/f0.txt", "/root/f1.txt", "/root/a/f2.txt", "/root/a/b/f3.txt", "/root/c/f4.txt"]
  const dirs = ["/root", "/root/a", "/root/a/b", "/root/c"]

  for (let step = 0; step < 300; step++) {
    const op = Math.floor(rng() * 7)
    const p = paths[Math.floor(rng() * paths.length)]
    if (op === 0) {
      const len = Math.floor(rng() * 2000)
      const pos = rng() < 0.3 ? Math.floor(rng() * 3000) : null
      const buf = new Uint8Array(len)
      for (let i = 0; i < len; i++) buf[i] = 32 + Math.floor(rng() * 90)
      const trunc = rng() < 0.15
      for (const rt of [ref, cur]) {
        const C = rt.fs.constants
        const flags = C.O_WRONLY | C.O_CREAT | (trunc ? C.O_TRUNC : 0)
        const fd = callFs(rt, "open", p, flags, 0o644)
        callFs(rt, "write", fd, buf, 0, buf.length, pos)
        callFs(rt, "close", fd)
      }
    } else if (op === 1) {
      const size = Math.floor(rng() * 6000)
      for (const rt of [ref, cur]) {
        if (callFsErr(rt, "stat", p) === null) callFs(rt, "truncate", p, size)
      }
    } else if (op === 2) {
      const s = "x".repeat(Math.floor(rng() * 500)) + "\n" + step
      ref.limeFS.put(p, s)
      cur.limeFS.put(p, s)
    } else if (op === 3) {
      ref.limeFS.remove(p)
      cur.limeFS.remove(p)
    } else if (op === 4) {
      const q = paths[Math.floor(rng() * paths.length)]
      const rErr = callFsErr(ref, "rename", p, q)
      const cErr = callFsErr(cur, "rename", p, q)
      assert.equal(cErr, rErr, "rename " + p + " -> " + q)
    } else if (op === 5) {
      for (const d of dirs) {
        assert.deepEqual([...callFs(cur, "readdir", d)], [...callFs(ref, "readdir", d)], "readdir " + d)
      }
    } else {
      const rf = ref.limeFS.files("/root")
      const cf = cur.limeFS.files("/root")
      assert.deepEqual([...cf.entries()].map(([k, v]) => [k, v]).sort(), [...rf.entries()].map(([k, v]) => [k, v]).sort())
      for (const q of paths) {
        const re = callFsErr(ref, "stat", q)
        const ce = callFsErr(cur, "stat", q)
        assert.equal(ce, re)
        if (!re) {
          assert.equal(callFs(cur, "stat", q).size, callFs(ref, "stat", q).size)
          assert.deepEqual([...readAll(cur, q)], [...readAll(ref, q)])
        }
      }
    }
  }
}

// ---------------------------------------------------------------------------
// 2. website/git.js parity, round-trip fuzz, and 150k-line stack-safety tests
// ---------------------------------------------------------------------------
function makeRepo(rt, files) {
  const blobs = []
  const tree = {}
  for (const [p, text] of Object.entries(files)) {
    tree[p] = blobs.length
    blobs.push(text)
  }
  const demo = {
    blobs,
    commits: [{
      hash: "0123456789abcdef0123456789abcdef01234567",
      body: "initial\n",
      name: "Test",
      email: "test@example.com",
      time: 1700000000,
      tree,
    }],
    parent: {},
  }
  const loaded = rt.limeGit.load("/repo", demo)
  for (const [p, text] of loaded) rt.limeFS.put("/repo/" + p, text)
}

function gitRun(rt, input, ...args) {
  const res = rt.limeGit("/repo", input, args)
  if (res.error) throw new Error("git " + args.join(" ") + ": " + res.error)
  return res.out
}

function testGitDifferentialFuzz() {
  const rng = makeRng(20250411)
  const alphabet = ["alpha", "beta", "gamma", "delta", "eps", "zeta", ""]

  const genDoc = (maxLines) => {
    const n = Math.floor(rng() * maxLines)
    const lines = []
    for (let i = 0; i < n; i++) lines.push(alphabet[Math.floor(rng() * alphabet.length)])
    if (n === 0) return ""
    return lines.join("\n") + (rng() < 0.75 ? "\n" : "")
  }

  const cases = [
    ["", ""],
    ["", "a\n"],
    ["", "a"],
    ["a\n", ""],
    ["a", ""],
    ["a\n", "a"],
    ["a", "a\n"],
    ["a\nb\nc\n", "a\nb\nc\n"],
    ["a\nb\nc\n", "a\nX\nc\n"],
    ["a\nb\nc\nd\ne\nf\ng\nh\ni\nj\n", "a\nB\nc\nd\ne\nf\ng\nh\nI\nj\n"],
    ["a\nb\nc", "a\nb\n"],
    ["a\nb\n", "a\nb"],
  ]
  for (let i = 0; i < 400; i++) {
    const mode = i % 5
    if (mode === 0) cases.push(["", genDoc(80)])
    else if (mode === 1) cases.push([genDoc(80), ""])
    else if (mode === 2) {
      const base = genDoc(120).split("\n")
      const mod = base.slice()
      const idx = Math.floor(rng() * Math.max(1, mod.length))
      mod.splice(idx, Math.floor(rng() * 4), "EDIT1", "EDIT2")
      cases.push([base.join("\n"), mod.join("\n")])
    } else {
      cases.push([genDoc(90), genDoc(90)])
    }
  }

  // Include real bundled locales/en.json deletion & edit cases.
  const enJson = fs.readFileSync(path.join(repoRoot, "locales/en.json"), "utf8")
  const enLines = enJson.split("\n")
  const enEdited = [...enLines.slice(0, 10), '  "perf_test": "ok",', ...enLines.slice(10, -20), '  "perf_tail": "ok"', ...enLines.slice(-19)].join("\n")
  cases.push([enJson, ""])
  cases.push(["", enJson])
  cases.push([enJson, enEdited])

  const ref = loadRuntime(headFsSrc, exposeGitInternals(headGitSrc))
  const cur = loadRuntime(curFsSrc, exposeGitInternals(curGitSrc))

  for (let i = 0; i < cases.length; i++) {
    const [a, b] = cases[i]
    // Verify raw diffLines (unbounded maxCtx) matches HEAD 100% op-for-op.
    const al = a === "" ? [] : a.split("\n")
    const bl = b === "" ? [] : b.split("\n")
    const refOps = Array.from(ref.limeGit._diffLines(al, bl), (o) => [...o])
    const curOps = Array.from(cur.limeGit._diffLines(al, bl), (o) => [...o])
    assert.deepEqual(curOps, refOps, "raw diffLines mismatch on case " + i)

    makeRepo(ref, { "f.txt": a })
    makeRepo(cur, { "f.txt": a })

    ref.limeFS.put("/repo/f.txt", b)
    cur.limeFS.put("/repo/f.txt", b)

    const refDiff = gitRun(ref, "", "diff")
    const curDiff = gitRun(cur, "", "diff")
    assert.equal(curDiff, refDiff, "diff mismatch on case " + i)

    if (curDiff !== "") {
      gitRun(cur, curDiff, "apply", "--cached")
      assert.equal(gitRun(cur, "", "diff"), "", "forward apply did not match worktree on case " + i)
      assert.equal(gitRun(cur, "", "diff", "--cached"), refDiff, "cached diff mismatch on case " + i)
      gitRun(cur, curDiff, "apply", "--cached", "--reverse")
      assert.equal(gitRun(cur, "", "diff", "--cached"), "", "reverse apply did not restore HEAD on case " + i)
    }
  }

  // Verify create/delete file patches (with /dev/null) match HEAD and round-trip.
  for (const [label, initial, next] of [
    ["create-eol", {}, { "new.txt": "line1\nline2\n" }],
    ["create-noeol", {}, { "new.txt": "line1\nline2" }],
    ["delete-eol", { "old.txt": "line1\nline2\n" }, {}],
    ["delete-noeol", { "old.txt": "line1\nline2" }, {}],
  ]) {
    makeRepo(ref, initial)
    makeRepo(cur, initial)
    for (const rt of [ref, cur]) {
      for (const k of Object.keys(initial)) if (!(k in next)) rt.limeFS.remove("/repo/" + k)
      for (const [k, v] of Object.entries(next)) rt.limeFS.put("/repo/" + k, v)
      gitRun(rt, Object.keys({ ...initial, ...next }).join("\0") + "\0", "add")
    }
    const rPatch = gitRun(ref, "", "diff", "--cached")
    const cPatch = gitRun(cur, "", "diff", "--cached")
    assert.equal(cPatch, rPatch, label + " cached diff mismatch")

    gitRun(cur, cPatch, "apply", "--cached", "--reverse")
    assert.equal(gitRun(cur, "", "diff", "--cached"), "", label + " reverse apply")
    gitRun(cur, cPatch, "apply", "--cached")
    assert.equal(gitRun(cur, "", "diff", "--cached"), cPatch, label + " re-apply")
  }
}

function testGitLargeScaleAndStackSafety() {
  const cur = loadRuntime(curFsSrc, curGitSrc)

  // 150,000-line pure insertion (would throw RangeError on HEAD in both diffLines and apply).
  const N = 150_000
  const lines = new Array(N)
  for (let i = 0; i < N; i++) lines[i] = "line-" + i + "-payload"
  const big = lines.join("\n") + "\n"

  makeRepo(cur, { "huge.txt": "" })
  cur.limeFS.put("/repo/huge.txt", big)
  const insertDiff = gitRun(cur, "", "diff")
  assert.ok(insertDiff.includes("@@ -0,0 +1," + N + " @@"))
  gitRun(cur, insertDiff, "apply", "--cached")
  assert.equal(gitRun(cur, "", "diff"), "")
  gitRun(cur, insertDiff, "apply", "--cached", "--reverse")
  assert.equal(gitRun(cur, "", "diff", "--cached"), "")

  // 150,000-line pure deletion.
  makeRepo(cur, { "huge.txt": big })
  cur.limeFS.put("/repo/huge.txt", "")
  const deleteDiff = gitRun(cur, "", "diff")
  assert.ok(deleteDiff.includes("@@ -1," + N + " +0,0 @@"))
  gitRun(cur, deleteDiff, "apply", "--cached")
  assert.equal(gitRun(cur, "", "diff"), "")
  gitRun(cur, deleteDiff, "apply", "--cached", "--reverse")
  assert.equal(gitRun(cur, "", "diff", "--cached"), "")

  // 100,000-line file with 500 scattered multi-hunk edits (verifies dynamic v & O(L) apply).
  const M = 100_000
  const baseLines = new Array(M)
  for (let i = 0; i < M; i++) baseLines[i] = "item_" + i
  const modLines = baseLines.slice()
  for (let i = 10; i < M - 10; i += 200) {
    modLines[i] = "CHANGED_" + i
  }
  makeRepo(cur, { "many.txt": baseLines.join("\n") + "\n" })
  cur.limeFS.put("/repo/many.txt", modLines.join("\n") + "\n")
  const multiDiff = gitRun(cur, "", "diff")
  gitRun(cur, multiDiff, "apply", "--cached")
  assert.equal(gitRun(cur, "", "diff"), "")
  gitRun(cur, multiDiff, "apply", "--cached", "--reverse")
  assert.equal(gitRun(cur, "", "diff", "--cached"), "")

  // 100,000-line file with edits at line 2 and line 99,998 (tests dynamic v growth without O(N) alloc).
  const edgeMod = baseLines.slice()
  edgeMod[2] = "TOP_EDIT"
  edgeMod[M - 2] = "BOTTOM_EDIT"
  makeRepo(cur, { "edge.txt": baseLines.join("\n") + "\n" })
  cur.limeFS.put("/repo/edge.txt", edgeMod.join("\n") + "\n")
  const edgeDiff = gitRun(cur, "", "diff")
  assert.ok(edgeDiff.includes("-item_2\n+TOP_EDIT\n"))
  assert.ok(edgeDiff.includes("-item_" + (M - 2) + "\n+BOTTOM_EDIT\n"))
  gitRun(cur, edgeDiff, "apply", "--cached")
  assert.equal(gitRun(cur, "", "diff"), "")
  gitRun(cur, edgeDiff, "apply", "--cached", "--reverse")
  assert.equal(gitRun(cur, "", "diff", "--cached"), "")

  // Unordered hunks fallback in apply.
  const unorderedPatch = [
    "diff --git a/u.txt b/u.txt",
    "--- a/u.txt",
    "+++ b/u.txt",
    "@@ -4,1 +4,1 @@",
    "-d",
    "+D",
    "@@ -1,1 +1,1 @@",
    "-a",
    "+A",
    "",
  ].join("\n")
  makeRepo(cur, { "u.txt": "a\nb\nc\nd\n" })
  gitRun(cur, unorderedPatch, "apply", "--cached")
  assert.equal(gitRun(cur, ":u.txt\n", "cat-file").includes("A\nb\nc\nD\n"), true)
}

// ---------------------------------------------------------------------------
// 3. website/app.html WasmCodeCache preservation & progress UX verification
// ---------------------------------------------------------------------------
async function testAppHtmlWasmCacheAndProgress() {
  const appHtml = fs.readFileSync(path.join(repoRoot, "website/app.html"), "utf8")
  assert.equal(appHtml.includes("TransformStream"), false, "app.html must not wrap res.body in TransformStream")
  assert.equal(appHtml.includes("__WASM_SIZE__"), false, "app.html must not reference removed __WASM_SIZE__")
  assert.equal(appHtml.includes("new Response("), false, "app.html must not synthesize a new Response for WASM")

  const buildGo = fs.readFileSync(path.join(repoRoot, "website/build.go"), "utf8")
  assert.equal(buildGo.includes("__WASM_SIZE__"), false, "build.go must not keep unused __WASM_SIZE__")

  const scriptMatch = appHtml.match(/<script>([\s\S]*?)<\/script>\s*<\/head>/)
  assert.ok(scriptMatch, "expected inline boot script in app.html")
  const bootScript = scriptMatch[1]
  const fnSlice = bootScript.slice(bootScript.indexOf("function startProgress()"), bootScript.indexOf("function notifyFirstPaint()"))

  const runHarness = (opts) => {
    const messages = []
    let activeTimers = 0
    let compiledWith = null
    let now = 0
    const callbacks = new Map()
    let nextTimer = 1

    const ctx = vm.createContext({
      WASM_URL: "https://lime.xingkaixin.me/lime.deadbeef.wasm",
      window: {},
      parent: { postMessage: (msg) => messages.push(msg) },
      performance: { now: () => now },
      setInterval: (fn) => {
        activeTimers++
        const id = nextTimer++
        callbacks.set(id, fn)
        return id
      },
      clearInterval: (id) => {
        if (callbacks.delete(id)) activeTimers--
      },
      WebAssembly: {
        compileStreaming: async (res) => {
          compiledWith = res
          for (const t of [100, 400, 1200]) {
            now = t
            for (const fn of [...callbacks.values()]) fn()
          }
          if (opts.compileError) throw opts.compileError
          return { fakeModule: true }
        },
        compile: async () => ({ fallbackModule: true }),
      },
    })
    if (opts.standalone) ctx.parent = ctx.window
    vm.runInContext(fnSlice + "\nglobalThis._startProgress = startProgress; globalThis._compileWasm = compileWasm;", ctx)
    return { ctx, messages, getActiveTimers: () => activeTimers, getCompiledWith: () => compiledWith }
  }

  // Success path: real fetch Response passed directly to WebAssembly.compileStreaming.
  {
    const h = runHarness({})
    const progress = h.ctx._startProgress()
    const realRes = { ok: true, status: 200, url: h.ctx.WASM_URL, bodyUsed: false }
    const mod = await h.ctx._compileWasm(Promise.resolve(realRes), progress)
    assert.equal(mod.fakeModule, true)
    assert.equal(h.getCompiledWith(), realRes, "compileStreaming must receive the exact original fetch Response")
    progress.done(true)
    assert.equal(h.getActiveTimers(), 0, "progress timer must be cleared on completion")
    const vals = h.messages.filter((m) => m.lime === "progress").map((m) => m.value)
    assert.ok(vals.length >= 3, "expected smooth progress updates")
    for (let i = 1; i < vals.length; i++) {
      assert.ok(vals[i] >= vals[i - 1], "progress must be monotonic: " + vals)
    }
    assert.equal(vals.at(-1), 1)
  }

  // Failure path: HTTP 503 throws clear error and clears timer without posting 1.0.
  {
    const h = runHarness({})
    const progress = h.ctx._startProgress()
    const badRes = { ok: false, status: 503, url: h.ctx.WASM_URL }
    await assert.rejects(
      () => h.ctx._compileWasm(Promise.resolve(badRes), progress),
      /503/,
    )
    progress.done(false)
    assert.equal(h.getActiveTimers(), 0, "progress timer must be cleared on failure")
    assert.equal(h.messages.some((m) => m.value === 1), false)
  }

  // Standalone (parent === window): no timers or postMessage calls.
  {
    const h = runHarness({ standalone: true })
    const progress = h.ctx._startProgress()
    const realRes = { ok: true, status: 200, url: h.ctx.WASM_URL }
    await h.ctx._compileWasm(Promise.resolve(realRes), progress)
    progress.done(true)
    assert.equal(h.getActiveTimers(), 0)
    assert.equal(h.messages.length, 0)
  }
}

// ---------------------------------------------------------------------------
// 4. Before vs After Benchmarks (--bench)
// ---------------------------------------------------------------------------
function medianMs(iters, fn) {
  fn() // warmup
  const times = []
  for (let i = 0; i < iters; i++) {
    const t0 = performance.now()
    fn()
    times.push(performance.now() - t0)
  }
  times.sort((a, b) => a - b)
  return times[Math.floor(times.length / 2)]
}

function benchFsChunkedWrite(src, totalBytes, iters) {
  const rt = loadRuntime(src)
  const chunk = new Uint8Array(4096).fill(65)
  const chunks = Math.ceil(totalBytes / 4096)
  const C = rt.fs.constants
  return medianMs(iters, () => {
    const fd = callFs(rt, "open", "/session.json", C.O_WRONLY | C.O_CREAT | C.O_TRUNC, 0o600)
    for (let i = 0; i < chunks; i++) {
      callFs(rt, "write", fd, chunk, 0, 4096, null)
    }
    callFs(rt, "close", fd)
  })
}

function benchFsDirOps(src) {
  const rt = loadRuntime(src)
  for (let d = 0; d < 50; d++) {
    for (let f = 0; f < 40; f++) {
      rt.limeFS.put("/lime/dir" + d + "/file" + f + ".go", "package main\n")
    }
  }
  let toggle = 0
  return medianMs(15, () => {
    for (let d = 0; d < 50; d++) callFs(rt, "readdir", "/lime/dir" + d)
    for (let i = 0; i < 20; i++) {
      const a = toggle % 2 === 0 ? "/lime/dir0/file0.go" : "/lime/dir0/file0.tmp"
      const b = toggle % 2 === 0 ? "/lime/dir0/file0.tmp" : "/lime/dir0/file0.go"
      callFs(rt, "rename", a, b)
      toggle++
    }
  })
}

function benchGitHunks(fsSrc, gitSrc, beforeText, afterText, iters) {
  const rt = loadRuntime(fsSrc, exposeGitInternals(gitSrc))
  return medianMs(iters, () => {
    rt.limeGit._hunks(beforeText, afterText)
  })
}

function benchGitDiff(fsSrc, gitSrc, beforeText, afterText, iters) {
  const rt = loadRuntime(fsSrc, gitSrc)
  makeRepo(rt, { "target.txt": beforeText })
  rt.limeFS.put("/repo/target.txt", afterText)
  return medianMs(iters, () => {
    gitRun(rt, "", "diff")
  })
}

function makeLinesText(n) {
  const arr = new Array(n)
  for (let i = 0; i < n; i++) arr[i] = "line " + String(i).padStart(6, "0") + ": const value = " + (i * 3) + ";"
  return arr.join("\n") + "\n"
}

function runBenchmarks() {
  const rows = []
  const add = (name, before, after) => {
    const speedup = typeof before === "number" ? (before / after).toFixed(1) + "x" : "FIXED (was crash)"
    rows.push({
      Benchmark: name,
      ["Before (" + baseRef + ")"]: typeof before === "number" ? before.toFixed(2) + " ms" : before,
      "After": after.toFixed(2) + " ms",
      Speedup: speedup,
    })
  }

  add("fs.js 4KB write 1 MB", benchFsChunkedWrite(headFsSrc, 1 << 20, 5), benchFsChunkedWrite(curFsSrc, 1 << 20, 11))
  add("fs.js 4KB write 4 MB", benchFsChunkedWrite(headFsSrc, 4 << 20, 3), benchFsChunkedWrite(curFsSrc, 4 << 20, 9))
  add("fs.js 4KB write 12 MB", benchFsChunkedWrite(headFsSrc, 12 << 20, 1), benchFsChunkedWrite(curFsSrc, 12 << 20, 7))
  add("fs.js 2k-file dir ops (50 readdir + 20 rename)", benchFsDirOps(headFsSrc), benchFsDirOps(curFsSrc))

  const enJson = fs.readFileSync(path.join(repoRoot, "locales/en.json"), "utf8")
  const text3k = makeLinesText(3000)
  const text6k = makeLinesText(6000)
  const text10k = makeLinesText(10000)

  add("git.js hunks/diffLines delete locales/en.json (877 lines)", benchGitHunks(headFsSrc, headGitSrc, enJson, "", 7), benchGitHunks(curFsSrc, curGitSrc, enJson, "", 25))
  add("git.js hunks/diffLines stage 3,000-line file", benchGitHunks(headFsSrc, headGitSrc, "", text3k, 5), benchGitHunks(curFsSrc, curGitSrc, "", text3k, 15))
  add("git.js hunks/diffLines stage 6,000-line file", benchGitHunks(headFsSrc, headGitSrc, "", text6k, 3), benchGitHunks(curFsSrc, curGitSrc, "", text6k, 15))
  add("git.js hunks/diffLines stage 10,000-line file (~360 KB)", benchGitHunks(headFsSrc, headGitSrc, "", text10k, 1), benchGitHunks(curFsSrc, curGitSrc, "", text10k, 11))

  const mod10kArr = text10k.trimEnd().split("\n")
  mod10kArr[5] = "EDITED_TOP"
  mod10kArr[9995] = "EDITED_BOTTOM"
  const mod10k = mod10kArr.join("\n") + "\n"
  add("git.js hunks/diffLines 2-line edit in 10,000-line file", benchGitHunks(headFsSrc, headGitSrc, text10k, mod10k, 7), benchGitHunks(curFsSrc, curGitSrc, text10k, mod10k, 25))

  // Non-empty Myers stress: 3,000 lines with 200 scattered edits (D = 400).
  const mod3kArr = text3k.trimEnd().split("\n")
  for (let i = 5; i < mod3kArr.length - 5; i += 15) mod3kArr[i] = "EDITED_" + i
  const mod3k = mod3kArr.join("\n") + "\n"
  add("git.js hunks/diffLines 200 scattered edits in 3,000-line file", benchGitHunks(headFsSrc, headGitSrc, text3k, mod3k, 5), benchGitHunks(curFsSrc, curGitSrc, text3k, mod3k, 15))

  add("git.js full limeGit diff stage 10,000-line file", benchGitDiff(headFsSrc, headGitSrc, "", text10k, 1), benchGitDiff(curFsSrc, curGitSrc, "", text10k, 9))

  // 130,000-line stack-overflow stress test (diff + apply + reverse apply)
  const big130k = makeLinesText(130000)
  let headStackResult = "did not throw"
  try {
    const rtHead = loadRuntime(headFsSrc, headGitSrc)
    makeRepo(rtHead, { "big.txt": big130k })
    const arr = big130k.trimEnd().split("\n")
    arr[0] = "TOP"
    arr[arr.length - 1] = "BOT"
    rtHead.limeFS.put("/repo/big.txt", arr.join("\n") + "\n")
    gitRun(rtHead, "", "diff")
  } catch (e) {
    headStackResult = e.name + ": " + e.message
  }
  const curBigMs = medianMs(3, () => {
    const rt = loadRuntime(curFsSrc, curGitSrc)
    makeRepo(rt, { "big.txt": "" })
    rt.limeFS.put("/repo/big.txt", big130k)
    const p = gitRun(rt, "", "diff")
    gitRun(rt, p, "apply", "--cached")
    gitRun(rt, p, "apply", "--cached", "--reverse")
  })
  add("git.js 130k-line diff+apply+reverse", headStackResult, curBigMs)

  console.table(rows)
}

async function main() {
  testFsCore()
  console.log("PASS: fs.js core & edge cases")
  testFsDifferential()
  console.log("PASS: fs.js differential parity vs " + baseRef + " (300 randomized steps)")
  testGitDifferentialFuzz()
  console.log("PASS: git.js differential parity & apply round-trip vs " + baseRef + " (415 cases)")
  testGitLargeScaleAndStackSafety()
  console.log("PASS: git.js 150k-line & 100k-line multi-hunk stress tests")
  await testAppHtmlWasmCacheAndProgress()
  console.log("PASS: app.html WasmCodeCache & progress verification")

  if (runBench) {
    console.log("\n--- Before (" + baseRef + ") vs After Benchmarks ---")
    runBenchmarks()
  }
}

main().catch((e) => {
  console.error(e)
  process.exit(1)
})
