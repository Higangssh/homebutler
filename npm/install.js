#!/usr/bin/env node
"use strict";

const { execSync } = require("child_process");
const { createHash } = require("crypto");
const fs = require("fs");
const path = require("path");
const https = require("https");
const { createWriteStream } = require("fs");
const { pipeline } = require("stream/promises");

const REPO = "Higangssh/homebutler";
const BIN_NAME = process.platform === "win32" ? "homebutler.exe" : "homebutler";
const BIN_DIR = path.join(__dirname, "bin");
const BIN_PATH = path.join(BIN_DIR, BIN_NAME);

function getPlatform() {
  const platform = process.platform;
  const arch = process.arch;

  const osMap = { linux: "linux", darwin: "darwin", win32: "windows" };
  const archMap = { x64: "amd64", arm64: "arm64" };

  const os = osMap[platform];
  const cpu = archMap[arch];

  if (!os || !cpu) {
    throw new Error(`Unsupported platform: ${platform}/${arch}`);
  }

  return { os, cpu };
}

function fetchJSON(url) {
  return new Promise((resolve, reject) => {
    const req = https.get(url, { headers: { "User-Agent": "homebutler-mcp" }, timeout: 10000 }, (res) => {
      if (res.statusCode >= 300 && res.statusCode < 400 && res.headers.location) {
        return fetchJSON(res.headers.location).then(resolve, reject);
      }
      if (res.statusCode !== 200) {
        return reject(new Error(`HTTP ${res.statusCode}`));
      }
      let data = "";
      res.on("data", (c) => (data += c));
      res.on("end", () => {
        try { resolve(JSON.parse(data)); } catch (e) { reject(e); }
      });
    });
    req.on("error", reject);
    req.on("timeout", () => { req.destroy(); reject(new Error("timeout")); });
  });
}

async function getVersion() {
  try {
    const data = await fetchJSON(
      `https://api.github.com/repos/${REPO}/releases/latest`
    );
    if (data.tag_name) return data.tag_name.replace(/^v/, "");
  } catch {}
  return require("./package.json").version;
}

function fetch(url) {
  return new Promise((resolve, reject) => {
    const req = https.get(url, { headers: { "User-Agent": "homebutler-mcp" }, timeout: 60000 }, (res) => {
      if (res.statusCode >= 300 && res.statusCode < 400 && res.headers.location) {
        return fetch(res.headers.location).then(resolve, reject);
      }
      if (res.statusCode !== 200) {
        return reject(new Error(`HTTP ${res.statusCode} for ${url}`));
      }
      resolve(res);
    });
    req.on("error", reject);
    req.on("timeout", () => { req.destroy(); reject(new Error("download timeout")); });
  });
}

// verify stops unless the archive is the one the release lists. It catches a
// download that was damaged or swapped on the way, not a release that was
// tampered with, whose checksums would match.
async function verify(file, assetName, tag) {
  const url = `https://github.com/${REPO}/releases/download/${tag}/checksums.txt`;
  let list = "";
  for await (const chunk of await fetch(url)) list += chunk;
  const line = list.split("\n").map((l) => l.trim().split(/\s+/)).find((l) => l[1] === assetName);
  if (!line) {
    throw new Error(`${url} has no line for ${assetName}`);
  }
  const sum = createHash("sha256").update(fs.readFileSync(file)).digest("hex");
  if (sum !== line[0]) {
    throw new Error(`the checksum of ${assetName} is wrong (expected ${line[0]}, got ${sum})`);
  }
}

async function downloadAndExtract() {
  const { os, cpu } = getPlatform();
  const version = await getVersion();
  const tag = `v${version}`;

  const ext = os === "windows" ? "zip" : "tar.gz";
  const assetName = `homebutler_${version}_${os}_${cpu}.${ext}`;
  const url = `https://github.com/${REPO}/releases/download/${tag}/${assetName}`;

  // Windows has no unzip. Its own tar.exe, in System32 since Windows 10
  // 1803, reads a zip; named by path, because the tar that Git for Windows
  // puts first on PATH is GNU tar, which does not. Checked before the
  // download, so an older Windows is told what to do instead of ENOENT.
  const winTar = path.join(process.env.SystemRoot || "C:\\Windows", "System32", "tar.exe");
  if (ext === "zip" && !fs.existsSync(winTar)) {
    throw new Error(
      `${winTar} was not found; it comes with Windows 10 1803 and later. ` +
        `Download ${url}, extract homebutler.exe from it, and put it at ${BIN_PATH}`
    );
  }

  process.stderr.write(`Downloading homebutler ${tag} for ${os}/${cpu}...\n`);

  fs.mkdirSync(BIN_DIR, { recursive: true });

  const tmpFile = path.join(BIN_DIR, assetName);
  const stream = createWriteStream(tmpFile);
  const res = await fetch(url);
  await pipeline(res, stream);
  try {
    await verify(tmpFile, assetName, tag);
  } catch (err) {
    fs.unlinkSync(tmpFile);
    throw err;
  }

  if (ext === "tar.gz") {
    execSync(`tar -xzf "${tmpFile}" -C "${BIN_DIR}"`, { stdio: "pipe" });
  } else {
    execSync(`"${winTar}" -xf "${tmpFile}" -C "${BIN_DIR}"`, { stdio: "pipe" });
  }

  // Find the binary (goreleaser puts it inside a directory or at root)
  if (!fs.existsSync(BIN_PATH)) {
    const found = findFile(BIN_DIR, BIN_NAME);
    if (found && found !== BIN_PATH) {
      fs.renameSync(found, BIN_PATH);
    }
  }

  if (!fs.existsSync(BIN_PATH)) {
    throw new Error(`Binary not found after extraction: ${BIN_PATH}`);
  }

  fs.chmodSync(BIN_PATH, 0o755);

  // Cleanup
  fs.unlinkSync(tmpFile);
  for (const entry of fs.readdirSync(BIN_DIR)) {
    const full = path.join(BIN_DIR, entry);
    if (fs.statSync(full).isDirectory()) {
      fs.rmSync(full, { recursive: true });
    }
  }

  process.stderr.write(`homebutler ${tag} installed successfully.\n`);
}

function findFile(dir, name) {
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, entry.name);
    if (entry.isFile() && entry.name === name) return full;
    if (entry.isDirectory()) {
      const found = findFile(full, name);
      if (found) return found;
    }
  }
  return null;
}

async function main() {
  // Skip if binary already exists and is correct version
  if (fs.existsSync(BIN_PATH)) {
    try {
      const version = await getVersion();
      const out = execSync(`"${BIN_PATH}" version`, { encoding: "utf8" });
      if (out.includes(version)) {
        process.stderr.write(`homebutler ${version} already installed.\n`);
        process.exit(0);
      }
    } catch {}
  }

  await downloadAndExtract();
}

main().catch((err) => {
  process.stderr.write(`Failed to install homebutler: ${err.message}\n`);
  // Don't exit(1) during postinstall — let run.js handle lazy install
  // This prevents npm install -g from failing if download is slow
  if (process.env.npm_lifecycle_event === "postinstall") {
    process.stderr.write("Binary will be downloaded on first run.\n");
    process.exit(0);
  }
  process.exit(1);
});
