import { copyFileSync, renameSync, writeFileSync } from "node:fs";

const output = new URL("../../internal/desktop/assets/ui/", import.meta.url);
renameSync(new URL("app.html", output), new URL("index.html", output));
copyFileSync(new URL("../public/theme.js", import.meta.url), new URL("theme.js", output));
writeFileSync(new URL(".gitkeep", output), "");
