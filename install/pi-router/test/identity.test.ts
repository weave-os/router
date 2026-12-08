import assert from "node:assert/strict";
import test from "node:test";
import { readIdentity } from "../src/config.js";

const IDENTITY_ENV = ["WEAVE_USER_EMAIL", "WEAVE_USER_NAME", "GIT_CONFIG_COUNT", "GIT_CONFIG_KEY_0", "GIT_CONFIG_VALUE_0", "GIT_CONFIG_KEY_1", "GIT_CONFIG_VALUE_1"];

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

test("a git email alone never becomes the identity email", () => {
	withEnv(gitIdentity, () => {
		const id = readIdentity();
		assert.equal(id.email, undefined);
		assert.equal(id.name, "Git Dev");
	});
});

test("WEAVE_USER_EMAIL is still sent when a git email is configured", () => {
	withEnv({ ...gitIdentity, WEAVE_USER_EMAIL: " explicit@example.invalid " }, () => {
		assert.equal(readIdentity().email, "explicit@example.invalid");
	});
});
