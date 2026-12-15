const WASM_PATH = /^\/lime\.[0-9a-f]+\.wasm$/

function conditionalHeaders(req) {
  const h = new Headers()
  for (const name of ["if-none-match", "if-modified-since"]) {
    const v = req.headers.get(name)
    if (v) h.set(name, v)
  }
  return h
}

function encodingQ(header, target) {
  let exact = null
  let wildcard = null
  for (const part of header.split(",")) {
    const [rawName, ...params] = part.trim().toLowerCase().split(";")
    const name = rawName.trim()
    if (name !== target && name !== "*") continue
    let q = 1
    for (const p of params) {
      const [k, v] = p.split("=")
      if (k && k.trim() === "q" && v !== undefined) {
        q = Number(v.trim())
      }
    }
    if (!Number.isFinite(q)) continue
    if (name === target) exact = q
    else wildcard = q
  }
  if (exact !== null) return exact
  return wildcard ?? 0
}

export default {
  async fetch(request, env) {
    const url = new URL(request.url)
    if (!WASM_PATH.test(url.pathname)) {
      return env.ASSETS.fetch(request)
    }
    if (request.method !== "GET" && request.method !== "HEAD") {
      return new Response("Method Not Allowed", { status: 405 })
    }

    // Cloudflare rewrites request.headers["accept-encoding"] to "br, gzip" at
    // the edge and preserves the client's original header in cf.clientAcceptEncoding.
    const accept = request.cf?.clientAcceptEncoding ?? request.headers.get("accept-encoding") ?? ""
    const variants = [
      { ext: ".br", encoding: "br", q: encodingQ(accept, "br") },
      { ext: ".gz", encoding: "gzip", q: encodingQ(accept, "gzip") },
    ].filter((v) => v.q > 0).sort((a, b) => b.q - a.q)

    const fwdHeaders = conditionalHeaders(request)
    for (const v of variants) {
      const assetReq = new Request(new URL(url.pathname + v.ext, url), {
        method: request.method,
        headers: fwdHeaders,
      })
      const res = await env.ASSETS.fetch(assetReq)
      if (!res.ok && res.status !== 304) continue

      const headers = new Headers(res.headers)
      headers.set("Content-Type", "application/wasm")
      headers.set("Cache-Control", "public, max-age=31536000, immutable")
      headers.set("Vary", "Accept-Encoding")
      if (res.status === 200) {
        headers.set("Content-Encoding", v.encoding)
      }
      return new Response(request.method === "HEAD" || res.status === 304 ? null : res.body, {
        status: res.status,
        statusText: res.statusText,
        headers,
        encodeBody: "manual",
      })
    }

    const gzRes = await env.ASSETS.fetch(new Request(new URL(url.pathname + ".gz", url), {
      method: request.method,
    }))
    if (gzRes.ok) {
      const headers = new Headers()
      headers.set("Content-Type", "application/wasm")
      headers.set("Cache-Control", "public, max-age=31536000, immutable")
      headers.set("Vary", "Accept-Encoding")
      if (request.method === "HEAD") {
        return new Response(null, { status: 200, headers })
      }
      return new Response(gzRes.body.pipeThrough(new DecompressionStream("gzip")), {
        status: 200,
        headers,
      })
    }
    return env.ASSETS.fetch(request)
  },
}
