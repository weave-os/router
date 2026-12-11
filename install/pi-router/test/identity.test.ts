import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import * as fs from "node:fs";
import * as os from "node:os";
import * as path from "node:path";
import test from "node:test";

test("pi identity does not derive identity from git config", async () => {
	const home = fs.mkdtempSync(path.join(os.tmpdir(), "weave-pi-identity-"));
	const previousHome = process.env.HOME;
	const previousEmail = process.env.WEAVE_USER_EMAIL;
	const previousName = process.env.WEAVE_USER_NAME;
	try {
		process.env.HOME = home;
		delete process.env.WEAVE_USER_EMAIL;
		delete process.env.WEAVE_USER_NAME;
		execFileSync("git", ["config", "--global", "user.email", "dev@example.invalid"], { stdio: "ignore" });
		execFileSync("git", ["config", "--global", "user.name", "Developer"], { stdio: "ignore" });
		const { identityHeaders } = await import(`../src/config.js?identity-test-${Date.now()}`);
		const headers = identityHeaders("main", "rk_test");
		assert.equal(headers["X-Weave-User-Email"], undefined);
		assert.equal(headers["X-Weave-User-Name"], undefined);
	} finally {
		if (previousHome === undefined) delete process.env.HOME;
		else process.env.HOME = previousHome;
		if (previousEmail === undefined) delete process.env.WEAVE_USER_EMAIL;
		else process.env.WEAVE_USER_EMAIL = previousEmail;
		if (previousName === undefined) delete process.env.WEAVE_USER_NAME;
		else process.env.WEAVE_USER_NAME = previousName;
		fs.rmSync(home, { recursive: true, force: true });
	}
});
