import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import * as fs from "node:fs";
import * as os from "node:os";
import * as path from "node:path";
import test from "node:test";
import { identityHeaders } from "../src/config.js";

test("pi identity does not derive email from git config", () => {
	const home = fs.mkdtempSync(path.join(os.tmpdir(), "weave-pi-identity-"));
	const previousHome = process.env.HOME;
	const previousEmail = process.env.WEAVE_USER_EMAIL;
	try {
		process.env.HOME = home;
		delete process.env.WEAVE_USER_EMAIL;
		execFileSync("git", ["config", "--global", "user.email", "dev@example.invalid"], { stdio: "ignore" });
		assert.equal(identityHeaders("main", "rk_test")["X-Weave-User-Email"], undefined);
	} finally {
		if (previousHome === undefined) delete process.env.HOME;
		else process.env.HOME = previousHome;
		if (previousEmail === undefined) delete process.env.WEAVE_USER_EMAIL;
		else process.env.WEAVE_USER_EMAIL = previousEmail;
		fs.rmSync(home, { recursive: true, force: true });
	}
});
