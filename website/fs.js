// An in-memory file system for Lime in browsers: it stands in for Node's
// fs, which Go's syscall package calls there. limeFS fills it.
(() => {
  const C = { O_RDONLY: 0, O_WRONLY: 1, O_RDWR: 2, O_CREAT: 64, O_EXCL: 128, O_TRUNC: 512, O_APPEND: 1024, O_DIRECTORY: 65536 }
  const MIN_CAP = 4096
  const nodes = new Map()
  const fds = new Map()
  const encoder = new TextEncoder()
  const decoder = new TextDecoder()
  let nextIno = 1, nextFd = 100
  const fail = (code) => Object.assign(new Error(code), { code })
  const now = () => Date.now()

  const norm = (p) => {
    const out = []
    for (const part of String(p).split("/")) {
      if (part === "" || part === ".") continue
      if (part === "..") out.pop()
      else out.push(part)
    }
    return "/" + out.join("/")
  }
  const dirOf = (p) => p === "/" ? "/" : p.slice(0, p.lastIndexOf("/")) || "/"
  const baseOf = (p) => p.slice(p.lastIndexOf("/") + 1)
  const make = (dir, data) => {
    const buf = dir ? new Uint8Array(0) : (data || new Uint8Array(0))
    return { dir, data: buf, size: buf.length, children: dir ? new Set() : null, ino: nextIno++, mtime: now() }
  }
  const setNode = (p, n) => {
    nodes.set(p, n)
    if (p !== "/") nodes.get(dirOf(p))?.children?.add(baseOf(p))
  }
  const deleteNode = (p) => {
    if (nodes.delete(p) && p !== "/") nodes.get(dirOf(p))?.children?.delete(baseOf(p))
  }
  const moveSubtree = (oldPath, newPath, n) => {
    nodes.delete(oldPath)
    nodes.set(newPath, n)
    if (n.dir) {
      for (const name of n.children) {
        const oldChild = oldPath === "/" ? "/" + name : oldPath + "/" + name
        const newChild = newPath === "/" ? "/" + name : newPath + "/" + name
        const child = nodes.get(oldChild)
        if (child) moveSubtree(oldChild, newChild, child)
      }
    }
  }
  nodes.set("/", make(true))
  const mkdirs = (p) => {
    p = norm(p)
    if (nodes.has(p)) return
    mkdirs(dirOf(p))
    setNode(p, make(true))
  }
  const put = (p, data) => {
    p = norm(p)
    mkdirs(dirOf(p))
    setNode(p, make(false, typeof data === "string" ? encoder.encode(data) : data))
  }
  const remove = (p) => {
    p = norm(p)
    if (nodes.get(p)?.dir === false) deleteNode(p)
  }
  const stat = (n) => {
    const size = n.dir ? 0 : n.size
    return {
      dev: 1, ino: n.ino, mode: n.dir ? 0o40755 : 0o100644, nlink: 1, uid: 0, gid: 0, rdev: 0,
      size, blksize: 4096, blocks: Math.ceil(size / 512),
      atimeMs: n.mtime, mtimeMs: n.mtime, ctimeMs: n.mtime,
      isDirectory: () => n.dir,
    }
  }
  const grow = (n, need) => {
    let cap = Math.max(MIN_CAP, n.data.length * 2)
    while (cap < need) cap *= 2
    const data = new Uint8Array(cap)
    if (n.size > 0) data.set(n.data.subarray(0, n.size))
    n.data = data
  }
  const resize = (n, size) => {
    if (size < 0) throw fail("EINVAL")
    if (size === n.size) return
    if (size > n.size) {
      if (size > n.data.length) grow(n, size)
      else n.data.fill(0, n.size, size)
    } else if (n.data.length > MIN_CAP && size * 4 <= n.data.length) {
      if (size === 0) {
        n.data = new Uint8Array(0)
      } else {
        let cap = MIN_CAP
        while (cap < size * 2) cap *= 2
        const data = new Uint8Array(cap)
        data.set(n.data.subarray(0, size))
        n.data = data
      }
    }
    n.size = size
  }
  const writeAt = (n, buf, at) => {
    const end = at + buf.length
    if (end > n.data.length) grow(n, end)
    else if (at > n.size) n.data.fill(0, n.size, at)
    if (buf.length > 0) n.data.set(buf, at)
    if (end > n.size) n.size = end
    n.mtime = now()
  }

  let line = ""
  const log = (buf) => {
    line += decoder.decode(buf)
    const nl = line.lastIndexOf("\n")
    if (nl >= 0) {
      console.log(line.slice(0, nl))
      line = line.slice(nl + 1)
    }
  }
  const write = (fd, buf, offset, length, position) => {
    buf = buf.subarray(offset, offset + length)
    if (fd === 1 || fd === 2) {
      log(buf)
      return buf.length
    }
    const f = fds.get(fd)
    if (!f) throw fail("EBADF")
    if (f.node.dir) throw fail("EISDIR")
    const at = position ?? (f.flags & C.O_APPEND ? f.node.size : f.pos)
    writeAt(f.node, buf, at)
    if (position == null) f.pos = at + buf.length
    return buf.length
  }
  const ok = (cb, fn) => {
    let v
    try {
      v = fn()
    } catch (e) {
      if (!e.code) console.error(e)
      return cb(e.code ? e : fail("EIO"))
    }
    cb(null, v)
  }
  const node = (p) => {
    const n = nodes.get(norm(p))
    if (!n) throw fail("ENOENT")
    return n
  }
  const file = (fd) => {
    const f = fds.get(fd)
    if (!f) throw fail("EBADF")
    return f
  }
  const noop = (...args) => args[args.length - 1](null)

  globalThis.fs = {
    constants: C,
    writeSync: (fd, buf) => write(fd, buf, 0, buf.length, null),
    write: (fd, buf, offset, length, position, cb) => ok(cb, () => write(fd, buf, offset, length, position)),
    open: (p, flags, mode, cb) => ok(cb, () => {
      p = norm(p)
      let n = nodes.get(p)
      if (n && flags & C.O_CREAT && flags & C.O_EXCL) throw fail("EEXIST")
      if (!n) {
        if (!(flags & C.O_CREAT)) throw fail("ENOENT")
        const parent = nodes.get(dirOf(p))
        if (!parent) throw fail("ENOENT")
        if (!parent.dir) throw fail("ENOTDIR")
        n = make(false)
        setNode(p, n)
      }
      if (n.dir && flags & (C.O_WRONLY | C.O_RDWR)) throw fail("EISDIR")
      if (!n.dir && flags & C.O_DIRECTORY) throw fail("ENOTDIR")
      if (flags & C.O_TRUNC) resize(n, 0)
      fds.set(nextFd, { node: n, pos: 0, flags })
      return nextFd++
    }),
    close: (fd, cb) => ok(cb, () => { file(fd); fds.delete(fd) }),
    read: (fd, buf, offset, length, position, cb) => ok(cb, () => {
      const f = file(fd)
      if (f.node.dir) throw fail("EISDIR")
      const at = position ?? f.pos
      const n = Math.max(0, Math.min(length, f.node.size - at))
      if (n > 0) buf.set(f.node.data.subarray(at, at + n), offset)
      if (position == null) f.pos = at + n
      return n
    }),
    fstat: (fd, cb) => ok(cb, () => stat(file(fd).node)),
    stat: (p, cb) => ok(cb, () => stat(node(p))),
    lstat: (p, cb) => ok(cb, () => stat(node(p))),
    readdir: (p, cb) => ok(cb, () => {
      const n = node(p)
      if (!n.dir) throw fail("ENOTDIR")
      return [...n.children].sort()
    }),
    mkdir: (p, perm, cb) => ok(cb, () => {
      p = norm(p)
      if (nodes.has(p)) throw fail("EEXIST")
      if (!nodes.get(dirOf(p))?.dir) throw fail("ENOENT")
      setNode(p, make(true))
    }),
    rmdir: (p, cb) => ok(cb, () => {
      p = norm(p)
      const n = node(p)
      if (!n.dir) throw fail("ENOTDIR")
      if (n.children.size) throw fail("ENOTEMPTY")
      if (p === "/") throw fail("EBUSY")
      deleteNode(p)
    }),
    unlink: (p, cb) => ok(cb, () => {
      p = norm(p)
      if (node(p).dir) throw fail("EISDIR")
      deleteNode(p)
    }),
    rename: (from, to, cb) => ok(cb, () => {
      from = norm(from), to = norm(to)
      const src = node(from)
      const dstParent = nodes.get(dirOf(to))
      if (!dstParent?.dir) throw fail("ENOENT")
      if (from === to) return
      if (from === "/") throw fail("EBUSY")
      if (src.dir && to.startsWith(from + "/")) throw fail("EINVAL")
      const dst = nodes.get(to)
      if (dst) {
        if (dst.dir && !src.dir) throw fail("EISDIR")
        if (!dst.dir && src.dir) throw fail("ENOTDIR")
        if (dst.dir && dst.children.size) throw fail("ENOTEMPTY")
      }
      nodes.get(dirOf(from))?.children?.delete(baseOf(from))
      moveSubtree(from, to, src)
      dstParent.children.add(baseOf(to))
    }),
    truncate: (p, len, cb) => ok(cb, () => {
      const n = node(p)
      if (n.dir) throw fail("EISDIR")
      resize(n, len)
    }),
    ftruncate: (fd, len, cb) => ok(cb, () => {
      const n = file(fd).node
      if (n.dir) throw fail("EISDIR")
      resize(n, len)
    }),
    readlink: (p, cb) => ok(cb, () => { node(p); throw fail("EINVAL") }),
    link: (a, b, cb) => cb(fail("ENOSYS")),
    symlink: (a, b, cb) => cb(fail("ENOSYS")),
    chmod: noop, fchmod: noop, chown: noop, fchown: noop, lchown: noop, utimes: noop, futimes: noop, fsync: noop,
  }

  const files = (root) => {
    const base = norm(root)
    const texts = new Map()
    const rootNode = nodes.get(base)
    if (!rootNode?.dir) return texts
    const walk = (dirPath, dirNode, relPrefix) => {
      for (const name of dirNode.children) {
        const full = dirPath === "/" ? "/" + name : dirPath + "/" + name
        const child = nodes.get(full)
        if (!child) continue
        const rel = relPrefix + name
        if (child.dir) {
          if (relPrefix === "" && name === ".git") continue
          walk(full, child, rel + "/")
        } else {
          texts.set(rel, decoder.decode(child.data.subarray(0, child.size)))
        }
      }
    }
    walk(base, rootNode, "")
    return texts
  }

  globalThis.limeFS = { put, remove, mkdirs, files }
})()
