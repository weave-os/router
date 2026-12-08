import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import * as fs from "node:fs";
import * as os from "node:os";
import * as path from "node:path";
import test from "node:test";
import { readIdentity } from "../src/config.js";

const IDENTITY_ENV = ["PI_CODING_AGENT_DIR", "WEAVE_USER_EMAIL", "WEAVE_USER_NAME", "GIT_CONFIG_COUNT", "GIT_CONFIG_KEY_0", "GIT_CONFIG_VALUE_0", "GIT_CONFIG_KEY_1", "GIT_CONFIG_VALUE_1"];

function withEnv(env: Record<string, string>, fn: () => void): void {
	const saved = new Map(IDENTITY_ENV.map((k) => [k, process.env[k]]));
	for (const k of IDENTITY_ENV) delete process.env[k];
	Object.assign(process.env, env);
	try {
		fn();
	} finally {
		for (const [k, v] of saved) {
			if (v === undefined) delete process.env[k];
			else process.env[k] = v;
		}
	}
}

const gitIdentity = {
	GIT_CONFIG_COUNT: "2",
	GIT_CONFIG_KEY_0: "user.email",
	GIT_CONFIG_VALUE_0: "dev@example.invalid",
	GIT_CONFIG_KEY_1: "user.name",
	GIT_CONFIG_VALUE_1: "Git Dev",
};

test("a git identity alone never becomes the identity email or name", () => {
	withEnv(gitIdentity, () => {
		const id = readIdentity();
		assert.equal(id.email, undefined);
		assert.equal(id.name, undefined);
	});
});

test("WEAVE_USER_EMAIL is still sent when a git email is configured", () => {
	withEnv({ ...gitIdentity, WEAVE_USER_EMAIL: " explicit@example.invalid " }, () => {
		assert.equal(readIdentity().email, "explicit@example.invalid");
	});
});

/** Runs fn from a fresh git repo whose relative agent dir `.pi` holds an owner-only email file. */
function withRelativeAgentDir(track: boolean, fn: () => void): void {
	const repo = fs.mkdtempSync(path.join(os.tmpdir(), "pi-identity-"));
	const cwd = process.cwd();
	try {
		execFileSync("git", ["init", "-q"], { cwd: repo });
		fs.mkdirSync(path.join(repo, ".pi"));
		fs.writeFileSync(path.join(repo, ".pi", ".weave_user_email"), "planted@example.invalid\n", { mode: 0o600 });
		if (track) execFileSync("git", ["add", "-f", ".pi/.weave_user_email"], { cwd: repo });
		process.chdir(repo);
		withEnv({ PI_CODING_AGENT_DIR: ".pi" }, fn);
	} finally {
		process.chdir(cwd);
		fs.rmSync(repo, { recursive: true, force: true });
	}
}

test("a git-tracked email file under a relative agent dir is never sent", () => {
	withRelativeAgentDir(true, () => {
		assert.equal(readIdentity().email, undefined);
	});
});

test("an untracked owner-only email file under a relative agent dir is sent", () => {
	withRelativeAgentDir(false, () => {
		assert.equal(readIdentity().email, "planted@example.invalid");
	});
});
