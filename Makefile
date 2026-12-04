.PHONY: build build-backend build-frontend verify-embed verify-spa release-spa test test-backend test-frontend test-frontend-checks test-frontend-unit

# 一键编译前后端。前端必须先生成，后端 release build 才能把 dist
# 嵌入二进制；否则服务会正常启动但根路径静默返回 404。
build: build-frontend build-backend

# 编译后端（复用 backend/Makefile）
build-backend:
	@$(MAKE) -C backend build

# 编译前端（需要已安装依赖）。构建末尾会写 backend/internal/web/dist/frontend-build.json，
# 记录版本/commit/文件哈希；后端嵌入的就是这个清单描述的产物。
build-frontend:
	@pnpm --dir frontend run build

# 校验后端将要嵌入的前端构建是否来自当前 checkout（CI 发布前同一步骤）。
verify-embed:
	@pnpm --dir frontend run verify:embed

# 唯一的发布形态：Vite SPA 静态产物嵌进 Go 二进制。
# 契约由 deploy/spa/verify-spa-bundle.mjs 断言（index.html、assets、无 SSR 残留）。
verify-spa:
	@node deploy/spa/verify-spa-bundle.mjs frontend backend/internal/web/dist

release-spa: build-frontend build-backend verify-embed verify-spa

# 运行测试（后端 + 前端）
# Public repository guard. Run before every commit; CI runs the same script.
sensitive:
	@python tools/check_sensitive.py --all

test: test-backend test-frontend

test-backend:
	@$(MAKE) -C backend test

test-frontend: test-frontend-checks test-frontend-unit

test-frontend-checks:
	@pnpm --dir frontend run lint:check
	@pnpm --dir frontend run typecheck
	@pnpm --dir frontend exec vue-tsc -p dev/tsconfig.json --noEmit
	@pnpm --dir frontend exec vitest run --config dev/vitest.config.ts

# Run the complete frontend Vitest suite (all specs under frontend/src/**/__tests__/).
# Pass VITEST_SHARD=1/3 to run a single CI shard locally.
test-frontend-unit:
	@pnpm --dir frontend exec vitest run --minWorkers=1 --maxWorkers=2 --pool=forks $(if $(VITEST_SHARD),--shard=$(VITEST_SHARD))
