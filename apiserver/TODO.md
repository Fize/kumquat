# API TODO

## 高优先级

### 1. 单元测试
- [x] 为 service 层添加单元测试（mock repository）
- [x] 为 handler 层添加 HTTP 测试
- [x] 添加 JWT 工具测试
- [ ] 补充更多边界条件测试
- [ ] 配置 CI/CD（GitHub Actions）

### 2. Repository 层
- [x] 创建 pkg/repository/user.go 接口
- [x] 创建 pkg/repository/role.go 接口
- [x] 创建 pkg/repository/module.go 接口
- [x] 创建 pkg/repository/project.go 接口
- [x] 基础 CRUD 走 Repository，复杂查询保留 *gorm.DB（务实设计，不过度抽象）

### 3. 统一错误处理
- [x] 创建 pkg/errors/code.go 定义错误码
- [x] 创建 pkg/errors/app_error.go 错误类型
- [x] 改造 handler 返回统一错误格式
- [x] 添加全局错误恢复中间件（Recovery + 统一 Response 格式）

### 4. Metrics 监控
- [x] Prometheus Metrics（ginserver NewMetricsCollector，:9090/metrics）
- [x] HTTP QPS/延迟/错误率指标自动采集

### 5. 链路追踪
- [x] X-Trace-ID 支持（ginserver TraceID 中间件自动注册）
- [x] 日志携带 trace_id 字段（ginserver GinLogger 自动处理）
- [x] OpenTelemetry Trace（ginserver 自动集成，stdout 或 OTLP）

### 6. API 文档
- [x] 添加 Swagger 注解
- [x] 维护唯一 OpenAPI 3 契约 `openapi/openapi.yaml`
- [x] 部署 Swagger UI（访问 http://localhost:8080/swagger/index.html）

## 已完成

- [x] 使用 go-ext 框架（config, ginserver, storage, log）
- [x] 分层架构（handler/service/model）
- [x] JWT 认证
- [x] 自定义 ACL 权限（Permission 表替代 Casbin）
- [x] 树形模块管理
- [x] 统一响应格式
- [x] Prometheus Metrics 监控（ginserver 自动集成，:9090/metrics）
- [x] OpenTelemetry Trace（ginserver 自动集成，stdout 输出）
- [x] 显式注册与 OpenAPI 契约一致的 REST 路由
- [x] 全局 Recovery 中间件 + 限流中间件
- [x] ResourceGateway 异步资源管理（Outbox 模式）
- [x] Engine 资源发现与自动同步

## ACL 权限扩展说明

### 当前设计（阶段1）
- Role → Permission（一对多，通过 role_id 外键关联）
- Permission 表字段：id, role_id(FK), resource, action, effect
- 预定义角色权限：
  - admin → (*, *, allow)
  - member → (module, read), (project, *), (user, read), (role, read)
  - guest → (*, read)
- 粗粒度鉴权：`RequireRole("admin")` 直接比对角色名
- 细粒度鉴权：`RequirePermission(roleService, "module", "read")` 查 Permission 表

### 阶段2 扩展（用户级权限覆盖）
- 在 Permission 表加 `user_id *uint` 列
- 用户级权限优先级高于角色级权限
- 实现：查询时优先查 user_id 匹配的规则，无则查 role_id 规则

### 阶段3 扩展（资源级权限）
- 在 Permission 表加 `resource_id *string` 列
- 支持"只能访问模块A下的项目"等细粒度控制
