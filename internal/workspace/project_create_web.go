package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	FastifyProjectTemplate ProjectTemplate = "fastify"
	HonoProjectTemplate    ProjectTemplate = "hono"
	ElysiaProjectTemplate  ProjectTemplate = "elysia"
)

// IsWebBackendTemplate reports whether template is a built-in JS/TS backend web template.
func IsWebBackendTemplate(template ProjectTemplate) bool {
	switch template {
	case FastifyProjectTemplate, HonoProjectTemplate, ElysiaProjectTemplate:
		return true
	default:
		return false
	}
}

func writeWebBackendProjectFiles(root *os.Root, stage string, request ProjectCreation) error {
	pkgName := sanitizeNPMPackageName(request.Name)
	runtimeChoice := strings.ToLower(strings.TrimSpace(request.Options["runtime"]))
	var files map[string]string
	switch request.Template {
	case FastifyProjectTemplate:
		files = fastifyProjectFiles(pkgName)
	case HonoProjectTemplate:
		files = honoProjectFiles(pkgName, runtimeChoice)
	case ElysiaProjectTemplate:
		files = elysiaProjectFiles(pkgName)
	default:
		return fmt.Errorf("unsupported web template: %s", request.Template)
	}

	for rel, content := range files {
		fullRel := filepath.Join(stage, filepath.FromSlash(rel))
		if dir := filepath.Dir(fullRel); dir != "." && dir != stage {
			if err := mkdirAllInRoot(root, dir); err != nil {
				return err
			}
		}
		f, err := root.OpenFile(fullRel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if err != nil {
			return err
		}
		_, writeErr := f.WriteString(content)
		if err = errors.Join(writeErr, f.Close()); err != nil {
			return err
		}
	}
	return nil
}

func mkdirAllInRoot(root *os.Root, rel string) error {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	cur := ""
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		if cur == "" {
			cur = part
		} else {
			cur = filepath.Join(cur, part)
		}
		if err := root.Mkdir(cur, 0755); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	return nil
}

func sanitizeNPMPackageName(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	res := strings.Trim(b.String(), "-.")
	if res == "" {
		return "app"
	}
	return res
}

func mustJSONIndent(v any) string {
	data, _ := json.MarshalIndent(v, "", "  ")
	return string(data) + "\n"
}

func fastifyProjectFiles(pkgName string) map[string]string {
	pkgJSON := mustJSONIndent(map[string]any{
		"name":    pkgName,
		"version": "0.1.0",
		"private": true,
		"type":    "module",
		"scripts": map[string]string{
			"dev":       "tsx watch src/index.ts",
			"build":     "tsc",
			"start":     "node dist/index.js",
			"typecheck": "tsc --noEmit",
		},
		"dependencies": map[string]string{
			"fastify": "^5.0.0",
		},
		"devDependencies": map[string]string{
			"@types/node": "^22.0.0",
			"tsx":         "^4.19.0",
			"typescript":  "^5.7.0",
		},
	})
	tsconfig := `{
  "compilerOptions": {
    "target": "ES2022",
    "module": "NodeNext",
    "moduleResolution": "NodeNext",
    "outDir": "dist",
    "rootDir": "src",
    "strict": true,
    "esModuleInterop": true,
    "skipLibCheck": true
  },
  "include": ["src"]
}
`
	indexTS := `import Fastify from "fastify";

const app = Fastify({ logger: true });

app.get("/", async () => {
  return { message: "Hello from Fastify!" };
});

app.get("/health", async () => {
  return { status: "ok" };
});

const port = Number(process.env.PORT ?? 3000);

app.listen({ port, host: "0.0.0.0" }).catch((err) => {
  app.log.error(err);
  process.exit(1);
});
`
	return map[string]string{
		"package.json":  pkgJSON,
		"tsconfig.json": tsconfig,
		"src/index.ts":  indexTS,
		".gitignore":    "node_modules/\ndist/\n.env\n",
		"README.md":     fmt.Sprintf("# %s\n\nFastify TypeScript service.\n\n```sh\nnpm install\nnpm run dev\n```\n", pkgName),
	}
}

func honoProjectFiles(pkgName, runtimeChoice string) map[string]string {
	isBun := runtimeChoice == "bun"
	deps := map[string]string{
		"hono": "^4.7.0",
	}
	scripts := map[string]string{
		"dev":       "tsx watch src/index.ts",
		"build":     "tsc",
		"start":     "node dist/index.js",
		"typecheck": "tsc --noEmit",
	}
	devDeps := map[string]string{
		"typescript": "^5.7.0",
	}
	indexTS := `import { serve } from "@hono/node-server";
import { Hono } from "hono";

const app = new Hono();

app.get("/", (c) => c.json({ message: "Hello from Hono!" }));
app.get("/health", (c) => c.json({ status: "ok" }));

const port = Number(process.env.PORT ?? 3000);
serve({ fetch: app.fetch, port });
console.log("Hono server listening on http://localhost:" + port);
`
	if isBun {
		scripts["dev"] = "bun run --hot src/index.ts"
		scripts["start"] = "bun run src/index.ts"
		devDeps["@types/bun"] = "latest"
		indexTS = `import { Hono } from "hono";

const app = new Hono();

app.get("/", (c) => c.json({ message: "Hello from Hono!" }));
app.get("/health", (c) => c.json({ status: "ok" }));

export default {
  port: Number(process.env.PORT ?? 3000),
  fetch: app.fetch,
};
`
	} else {
		deps["@hono/node-server"] = "^1.13.0"
		devDeps["@types/node"] = "^22.0.0"
		devDeps["tsx"] = "^4.19.0"
	}

	pkgJSON := mustJSONIndent(map[string]any{
		"name":            pkgName,
		"version":         "0.1.0",
		"private":         true,
		"type":            "module",
		"scripts":         scripts,
		"dependencies":    deps,
		"devDependencies": devDeps,
	})
	tsconfig := `{
  "compilerOptions": {
    "target": "ES2022",
    "module": "ESNext",
    "moduleResolution": "Bundler",
    "strict": true,
    "skipLibCheck": true,
    "outDir": "dist"
  },
  "include": ["src"]
}
`
	return map[string]string{
		"package.json":  pkgJSON,
		"tsconfig.json": tsconfig,
		"src/index.ts":  indexTS,
		".gitignore":    "node_modules/\ndist/\n.env\n",
		"README.md":     fmt.Sprintf("# %s\n\nHono TypeScript web API.\n\n```sh\nnpm install\nnpm run dev\n```\n", pkgName),
	}
}

func elysiaProjectFiles(pkgName string) map[string]string {
	pkgJSON := mustJSONIndent(map[string]any{
		"name":    pkgName,
		"version": "0.1.0",
		"private": true,
		"type":    "module",
		"scripts": map[string]string{
			"dev":       "bun run --watch src/index.ts",
			"start":     "bun run src/index.ts",
			"typecheck": "tsc --noEmit",
		},
		"dependencies": map[string]string{
			"elysia": "^1.2.0",
		},
		"devDependencies": map[string]string{
			"@types/bun": "latest",
			"typescript": "^5.7.0",
		},
	})
	tsconfig := `{
  "compilerOptions": {
    "target": "ES2022",
    "module": "ESNext",
    "moduleResolution": "Bundler",
    "strict": true,
    "skipLibCheck": true,
    "noEmit": true
  },
  "include": ["src"]
}
`
	indexTS := `import { Elysia } from "elysia";

const port = Number(process.env.PORT ?? 3000);

const app = new Elysia()
  .get("/", () => ({ message: "Hello from Elysia!" }))
  .get("/health", () => ({ status: "ok" }))
  .listen(port);

console.log(` + "`Elysia is running at ${app.server?.hostname}:${app.server?.port}`" + `);
`
	return map[string]string{
		"package.json":  pkgJSON,
		"tsconfig.json": tsconfig,
		"src/index.ts":  indexTS,
		".gitignore":    "node_modules/\ndist/\n.env\n",
		"README.md":     fmt.Sprintf("# %s\n\nElysia TypeScript service for Bun.\n\n```sh\nbun install\nbun run dev\n```\n", pkgName),
	}
}
