// Makes app.js from app.ts by removing the types. Needs only Node 22.13 or newer: node web/build.mjs
import { readFileSync, writeFileSync } from "node:fs";
import { stripTypeScriptTypes } from "node:module";

const source = readFileSync(new URL("app.ts", import.meta.url), "utf8");
const script = stripTypeScriptTypes(source).replace(/[ \t]+$/gm, "");
writeFileSync(new URL("app.js", import.meta.url), "// Made from app.ts by build.mjs. Change app.ts, not this file.\n" + script);
