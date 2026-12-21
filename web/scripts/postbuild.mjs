// Vite empties dist/ on build; the Go embed (`//go:embed all:dist`) needs the
// committed placeholder to exist even before the first build, so recreate it.
import { writeFileSync, mkdirSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";

const dist = join(dirname(fileURLToPath(import.meta.url)), "..", "dist");
mkdirSync(dist, { recursive: true });
writeFileSync(join(dist, ".gitkeep"), "");
console.log("postbuild: recreated dist/.gitkeep");
