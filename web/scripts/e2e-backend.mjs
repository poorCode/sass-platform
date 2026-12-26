#!/usr/bin/env node
/**
 * E2E backend harness for the Playwright suite (docs/operations/testing-strategy.md
 * §6): starts the real `console-api` against PostgreSQL + Redis, seeds the
 * deterministic fixtures through the test-only `console-api seed` subcommand
 * and keeps the API process in the foreground for Playwright's `webServer`.
 *
 * Steps:
 *   1. Verify PostgreSQL/Redis are reachable (start the shared
 *      `backend/docker-compose.test.yml` stack when they are not).
 *   2. Build `backend/console-api` and `backend/ops-api` into `web/.e2e/`
 *      when stale.
 *   3. Seed a dedicated E2E database (default `sass_platform_e2e_v1` on the
 *      default port, `sass_platform_e2e_<PLAYWRIGHT_PORT>` otherwise so
 *      concurrent local runs never share a database) with a unique per-run
 *      suffix; the resulting JSON (including the seeded ops admin account and
 *      per-slot ops target users) is written to `web/.e2e/seed.json`.
 *   4. Write temporary console-api + ops-api configs (chosen ports, DevServer
 *      disabled) and start both APIs, forwarding termination signals.
 *
 * Environment:
 *   PLAYWRIGHT_PORT        browser origin port (default 3100)
 *   E2E_CONSOLE_API_PORT   console-api port (default: 10000+PLAYWRIGHT_PORT
 *                          when PLAYWRIGHT_PORT is set, else 8081)
 *   E2E_OPS_API_PORT       ops-api port (default: 10001+PLAYWRIGHT_PORT when
 *                          PLAYWRIGHT_PORT is set, else 8082)
 *   E2E_DATABASE_NAME      E2E database name (default per port, see above)
 *   E2E_SEED_FILE          seed result JSON path (default web/.e2e/seed.json)
 *   E2E_SUFFIX             fixture suffix (default e2e<base36 timestamp>)
 *   E2E_SKIP_SEED=1        reuse the existing seed file / database rows
 *   TEST_DATABASE_URL / TEST_REDIS_ADDR  shared test stack addresses
 */
import { spawn } from "node:child_process";
import {
  existsSync,
  mkdirSync,
  readFileSync,
  readdirSync,
  statSync,
  writeFileSync,
} from "node:fs";
import net from "node:net";
import path from "node:path";
import { fileURLToPath } from "node:url";

const scriptDir = path.dirname(fileURLToPath(import.meta.url));
const webDir = path.resolve(scriptDir, "..");
const repoRoot = path.resolve(webDir, "..");
const backendDir = path.join(repoRoot, "backend");
const e2eDir = path.join(webDir, ".e2e");

const browserPort = Number(process.env.PLAYWRIGHT_PORT ?? 3100);
const apiPort = Number(
  process.env.E2E_CONSOLE_API_PORT ??
    (process.env.PLAYWRIGHT_PORT ? 10000 + browserPort : 8081),
);
const opsApiPort = Number(
  process.env.E2E_OPS_API_PORT ??
    (process.env.PLAYWRIGHT_PORT ? 10000 + browserPort + 1 : 8082),
);
const siteOrigin = `http://127.0.0.1:${browserPort}`;
const apiBase = `http://127.0.0.1:${apiPort}`;
const opsApiBase = `http://127.0.0.1:${opsApiPort}`;
const seedFile = process.env.E2E_SEED_FILE
  ? path.resolve(process.env.E2E_SEED_FILE)
  : path.join(e2eDir, "seed.json");
const suffix = process.env.E2E_SUFFIX ?? `e2e${Date.now().toString(36)}`;
const skipSeed = process.env.E2E_SKIP_SEED === "1";

const baseDatabaseUrl =
  process.env.TEST_DATABASE_URL ??
  "postgres://sass:sass@127.0.0.1:15432/sass_platform_test_v1?sslmode=disable";
const redisAddr = process.env.TEST_REDIS_ADDR ?? "127.0.0.1:16379";
const e2eDatabaseName =
  process.env.E2E_DATABASE_NAME ??
  (browserPort === 3100 ? "sass_platform_e2e_v1" : `sass_platform_e2e_${browserPort}`);

function databaseUrlFor(name) {
  const url = new URL(baseDatabaseUrl);
  url.pathname = `/${name}`;
  return url.toString();
}
const e2eDatabaseUrl = databaseUrlFor(e2eDatabaseName);

function log(message) {
  process.stderr.write(`[e2e-backend] ${message}\n`);
}

function run(command, args, options = {}) {
  return new Promise((resolve, reject) => {
    const child = spawn(command, args, { stdio: "inherit", ...options });
    child.on("error", reject);
    child.on("exit", (code, signal) => {
      if (code === 0) resolve();
      else reject(new Error(`${command} ${args.join(" ")} exited with ${code ?? signal}`));
    });
  });
}

function canConnect(host, port, timeoutMs = 1000) {
  return new Promise((resolve) => {
    const socket = net.connect({ host, port });
    const done = (ok) => {
      socket.destroy();
      resolve(ok);
    };
    socket.setTimeout(timeoutMs, () => done(false));
    socket.once("connect", () => done(true));
    socket.once("error", () => done(false));
  });
}

async function ensureStack() {
  const pg = new URL(baseDatabaseUrl);
  const [redisHost, redisPortRaw] = redisAddr.split(":");
  const pgHost = pg.hostname;
  const pgPort = Number(pg.port || 5432);
  const redisPort = Number(redisPortRaw || 6379);

  if ((await canConnect(pgHost, pgPort)) && (await canConnect(redisHost, redisPort))) {
    return;
  }
  log("test stack not reachable; starting backend/docker-compose.test.yml");
  await run(
    "docker",
    ["compose", "-f", path.join(backendDir, "docker-compose.test.yml"), "up", "-d", "--wait"],
    { cwd: repoRoot },
  ).catch((error) => {
    log(`failed to start compose stack: ${error.message}`);
  });
  const deadline = Date.now() + 30_000;
  while (Date.now() < deadline) {
    if ((await canConnect(pgHost, pgPort)) && (await canConnect(redisHost, redisPort))) return;
    await new Promise((r) => setTimeout(r, 500));
  }
  throw new Error(
    `PostgreSQL (${pgHost}:${pgPort}) / Redis (${redisHost}:${redisPort}) unreachable; run \`make compose-up\``,
  );
}

/** Newest mtime among files under dir matching filter (0 when missing). */
function newestMtime(dir, filter) {
  let newest = 0;
  let entries;
  try {
    entries = readdirSync(dir);
  } catch {
    return 0;
  }
  for (const name of entries) {
    const full = path.join(dir, name);
    let st;
    try {
      st = statSync(full);
    } catch {
      continue;
    }
    if (st.isDirectory()) {
      newest = Math.max(newest, newestMtime(full, filter));
    } else if (filter(full)) {
      newest = Math.max(newest, st.mtimeMs);
    }
  }
  return newest;
}

const consoleApiBin = path.join(e2eDir, "console-api");
const opsApiBin = path.join(e2eDir, "ops-api");

function goSourcesNewest(pkgDir) {
  return Math.max(
    newestMtime(path.join(backendDir, pkgDir), (f) => f.endsWith(".go") || f.endsWith(".api")),
    newestMtime(path.join(backendDir, "internal"), (f) => f.endsWith(".go")),
    newestMtime(path.join(backendDir, "migrations"), (f) => f.endsWith(".sql") || f.endsWith(".go")),
    existsSync(path.join(backendDir, "go.mod")) ? statSync(path.join(backendDir, "go.mod")).mtimeMs : 0,
  );
}

async function ensureGoBinary(name, pkgDir, outPath) {
  mkdirSync(e2eDir, { recursive: true });
  const sourcesNewest = goSourcesNewest(pkgDir);
  const binaryMtime = existsSync(outPath) ? statSync(outPath).mtimeMs : 0;
  if (binaryMtime >= sourcesNewest) {
    return;
  }
  log(`building ${name} binary for E2E`);
  await run("go", ["build", "-o", outPath, `./${pkgDir}`], {
    cwd: backendDir,
    env: { ...process.env, CGO_ENABLED: "0" },
  });
}

async function ensureConsoleApiBinary() {
  await ensureGoBinary("console-api", "console-api", consoleApiBin);
}

async function ensureOpsApiBinary() {
  await ensureGoBinary("ops-api", "ops-api", opsApiBin);
}

async function seed() {
  if (skipSeed && existsSync(seedFile)) {
    log(`reusing existing seed file ${seedFile}`);
    return;
  }
  mkdirSync(path.dirname(seedFile), { recursive: true });
  log(`seeding E2E database ${e2eDatabaseName} (suffix ${suffix})`);
  await run(
    consoleApiBin,
    [
      "seed",
      "-database-url",
      e2eDatabaseUrl,
      "-suffix",
      suffix,
      "-site-origin",
      siteOrigin,
      "-out",
      seedFile,
      "-catalog",
      path.join(repoRoot, "configs", "models.yaml"),
    ],
    { cwd: webDir, env: { ...process.env } },
  );
}

function writeServiceConfig(service, port) {
  const template = readFileSync(path.join(backendDir, service, "etc", `${service}.yaml`), "utf8");
  // Replace the port, quiet the logs and disable the DevServer metrics port
  // (9090/6060 must not clash with other local services or CI jobs).
  const config = template
    .replace(/^Port:\s*\d+/m, `Port: ${port}`)
    .replace(/^(\s*Level:\s*)\w+/m, "$1error")
    .replace(/^DevServer:\n(?:[ \t]+.*\n?)+/m, "DevServer:\n  Enabled: false\n");
  const configPath = path.join(e2eDir, `${service}.yaml`);
  writeFileSync(configPath, config);
  return configPath;
}

function writeApiConfig() {
  return writeServiceConfig("console-api", apiPort);
}

function writeOpsApiConfig() {
  return writeServiceConfig("ops-api", opsApiPort);
}

function waitForHealth(url, timeoutMs = 20_000) {
  return new Promise((resolve, reject) => {
    const deadline = Date.now() + timeoutMs;
    const attempt = async () => {
      try {
        const res = await fetch(url);
        if (res.ok) return resolve();
      } catch {
        // retry
      }
      if (Date.now() > deadline) return reject(new Error(`timed out waiting for ${url}`));
      setTimeout(attempt, 200);
    };
    void attempt();
  });
}

/**
 * Drops the per-run E2E database on shutdown so repeated local runs do not
 * fill the shared Postgres (the harness creates a fresh database per run).
 * Runs the test-only `console-api drop-e2e-db` subcommand; failures are
 * logged and ignored (the next run reuses or recreates the database anyway).
 */
async function dropE2EDatabase() {
  try {
    await run(consoleApiBin, ["drop-e2e-db", "-database-url", e2eDatabaseUrl], {
      cwd: backendDir,
      env: { ...process.env },
      stdio: "ignore",
    });
    log(`dropped E2E database ${e2eDatabaseName}`);
  } catch (error) {
    log(`could not drop E2E database ${e2eDatabaseName}: ${error.message}`);
  }
}

async function main() {
  await ensureStack();
  await ensureConsoleApiBinary();
  await ensureOpsApiBinary();
  await seed();
  const configPath = writeApiConfig();
  const opsConfigPath = writeOpsApiConfig();

  const env = {
    ...process.env,
    DATABASE_URL: e2eDatabaseUrl,
    REDIS_ADDR: redisAddr,
    SITE_ORIGIN: siteOrigin,
    SESSION_SECRET: "e2e-session-secret-not-for-production",
  };
  const opsEnv = {
    ...env,
    OPS_SESSION_SECRET: "e2e-ops-session-secret-not-for-production",
    CONSOLE_BASE_URL: siteOrigin,
    RETIRE_NOTICE_DAYS: "30",
  };

  log(`starting console-api on ${apiBase} (origin ${siteOrigin})`);
  const consoleChild = spawn(consoleApiBin, ["-f", configPath], {
    cwd: backendDir,
    env,
    stdio: "inherit",
  });
  log(`starting ops-api on ${opsApiBase} (origin ${siteOrigin})`);
  const opsChild = spawn(opsApiBin, ["-f", opsConfigPath], {
    cwd: backendDir,
    env: opsEnv,
    stdio: "inherit",
  });

  let shuttingDown = false;
  const finish = (code) => {
    // Drop the per-run E2E database once the API processes (which hold
    // connections to it) have exited, then exit with the original code.
    void dropE2EDatabase().finally(() => process.exit(code));
  };
  const shutdown = (code = 0) => {
    if (shuttingDown) return;
    shuttingDown = true;
    for (const child of [consoleChild, opsChild]) {
      if (!child.killed) {
        child.kill("SIGTERM");
      }
    }
    const timer = setTimeout(() => {
      for (const child of [consoleChild, opsChild]) {
        if (!child.killed) child.kill("SIGKILL");
      }
      finish(code);
    }, 3000);
    timer.unref();
    let remaining = 2;
    for (const child of [consoleChild, opsChild]) {
      child.once("exit", () => {
        remaining -= 1;
        if (remaining <= 0) {
          clearTimeout(timer);
          finish(code);
        }
      });
    }
  };
  process.on("SIGTERM", () => shutdown(0));
  process.on("SIGINT", () => shutdown(0));
  consoleChild.on("exit", (code, signal) => {
    if (!shuttingDown) {
      log(`console-api exited unexpectedly (${code ?? signal})`);
      shutdown(code ?? 1);
    }
  });
  opsChild.on("exit", (code, signal) => {
    if (!shuttingDown) {
      log(`ops-api exited unexpectedly (${code ?? signal})`);
      shutdown(code ?? 1);
    }
  });

  await Promise.all([
    waitForHealth(`${apiBase}/healthz`),
    waitForHealth(`${opsApiBase}/healthz`),
  ]);
  log("console-api and ops-api are ready");
}

main().catch((error) => {
  log(error instanceof Error ? error.message : String(error));
  process.exit(1);
});
