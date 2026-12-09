import { type ChildProcess, execFileSync, spawn } from "node:child_process";
import { chmodSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test as base } from "@playwright/test";

const binary = join(import.meta.dirname, "..", "..", "bin", "reprise");
const agent = `node ${join(import.meta.dirname, "fake-agent.mjs")}`;

/** A reprise with its own data folder and stand-ins for the AI tool, the browser opener and the clipboard. */
export class Reprise {
  readonly home = mkdtempSync(join(tmpdir(), "reprise-e2e-"));
  readonly env: NodeJS.ProcessEnv;
  url = "";
  private server: ChildProcess | undefined;

  constructor(agentMs = 300) {
    const bin = join(this.home, "bin");
    mkdirSync(bin);
    // the openers and clipboard tools only write down what they were handed
    const log = join(this.home, "handed-over.log");
    for (const [tool, script] of [
      ["open", `echo "open $*" >> "${log}"`],
      ["xdg-open", `echo "open $*" >> "${log}"`],
      ["pbcopy", `{ echo copied:; cat; echo; } >> "${log}"`],
      ["wl-copy", `{ echo copied:; cat; echo; } >> "${log}"`],
    ] as const) {
      writeFileSync(join(bin, tool), `#!/bin/sh\n${script}\n`);
      chmodSync(join(bin, tool), 0o755);
    }
    this.env = {
      ...process.env,
      REPRISE_HOME: this.home,
      PATH: `${bin}:${process.env["PATH"] ?? ""}`,
      FAKE_AGENT_MS: String(agentMs),
    };
    this.cli("config", "agent", agent);
  }

  /** Runs a reprise command against this data. */
  cli(...args: string[]): string {
    return execFileSync(binary, args, { env: this.env, encoding: "utf8" });
  }

  /** Imports people (first name only, each with an email) tagged with an event, and makes a campaign for it. */
  campaign(name: string, people: string[]): void {
    const csv = join(this.home, `${name}.csv`);
    writeFileSync(csv, `first_name,email\n${people.map((p) => `${p},${p.toLowerCase()}@example.com`).join("\n")}\n`);
    this.cli("import", csv, "--event", name);
    this.cli("campaign", name, "--event", name, "--brief", `great meeting you at ${name}`);
  }

  handedOver(): string {
    try {
      return readFileSync(join(this.home, "handed-over.log"), "utf8");
    } catch {
      return "";
    }
  }

  async start(): Promise<void> {
    const server = spawn(binary, ["serve", "--port", "0", "--no-open"], { env: this.env });
    this.server = server;
    this.url = await new Promise<string>((resolve, reject) => {
      server.stdout?.on("data", (chunk: Buffer) => {
        const url = /http:\/\/localhost:\d+/.exec(chunk.toString())?.[0];
        if (url) resolve(url);
      });
      server.on("exit", (code) => {
        reject(new Error(`reprise serve exited with ${String(code)}`));
      });
    });
  }

  stop(): void {
    this.server?.kill();
    rmSync(this.home, { recursive: true, force: true });
  }
}

export const test = base.extend<{ agentMs: number; reprise: Reprise }>({
  agentMs: [300, { option: true }], // how long the fake AI tool takes per draft
  reprise: async ({ agentMs }, use) => {
    const r = new Reprise(agentMs);
    await use(r);
    r.stop();
  },
});
export { expect } from "@playwright/test";
