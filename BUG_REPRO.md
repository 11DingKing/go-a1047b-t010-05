# Bug Reproduction

## 包的性质

当前 test_model_fix 保存的是被测模型修复后的结果源码，不是初始含 Bug 源码。要复现原始缺陷，必须检出下面固定的 parent SHA；不要在当前修复结果源码上期待重新出现修复前失败。生成系统使用的可信验证补丁和完整验证日志仅在本地留存，不提交到结果分支。

## 问题现象

服务停不下来。发版滚动更新的时候每个 Pod 都要等满宽限期被强杀，面板上一片 137。

```
$ time docker stop -t 20 arctic-express
elapsed=20s

$ docker inspect -f '{{.State.ExitCode}}' arctic-express
137
```

容器日志：

```
2026/08/17 00:50:03 arctic-express server listening on :56365
2026/08/17 00:50:13 shutdown signal received
2026/08/17 00:50:13 server stopped
```

SIGTERM 收到了，HTTP 服务也确实停了（"server stopped" 打出来了），但进程就是不退出，一直挂到宽限期结束被 SIGKILL。日志到这儿就没有下一行，没有 panic、没有报错、CPU 也不高。

跑多久都一样：刚起来就停是这样，跑了几分钟再停也是这样。把后台巡检间隔调得很长（TICK_INTERVAL=10m）同样如此，所以不是在等下一次巡检。

停机流程应该在收到信号后很快跑完、进程正常退出（退出码 0），不该被强杀。麻烦帮我修掉。已有测试跑一遍不要有回归。

## 含 Bug 版本

- 仓库：11DingKing/go-a1047b-t010-05
- 仓库地址：https://github.com/11DingKing/go-a1047b-t010-05.git
- parent SHA：129dcebbbaa9f19eb15ab239b1da4c9a606ae6c6

## 复现步骤

```bash
git clone -- https://github.com/11DingKing/go-a1047b-t010-05.git bug-repro
cd bug-repro
git checkout --detach 129dcebbbaa9f19eb15ab239b1da4c9a606ae6c6
go test ./internal/background/ -count=1 -timeout=120s
```

## 双架构完整错误信息

### linux/amd64

- 容器内复现预期退出码：1
- 容器内复现实际退出码：1

stdout：

```text
$ go test ./internal/background/ -count=1 -timeout=120s
--- FAIL: TestSchedulerStopCompletes (5.04s)
    scheduler_test.go:60: Stop after Start did not complete within 5s
--- FAIL: TestSchedulerStopCompletesAfterSeveralTicks (5.09s)
    scheduler_test.go:70: Stop after several ticks did not complete within 5s
--- FAIL: TestSchedulerStopCompletesWithLongInterval (5.03s)
    scheduler_test.go:80: Stop with a long tick interval did not complete within 5s
--- FAIL: TestSchedulerStopIsIdempotent (5.04s)
    scheduler_test.go:89: first Stop did not complete within 5s
2026/08/17 06:19:32 released 1 expired deposits: [bk_8a8d68161106e799]
--- FAIL: TestSchedulerStopCompletesAfterTickWork (5.06s)
    scheduler_test.go:193: Stop after tick work did not complete within 5s
FAIL
FAIL	arcticexpress/internal/background	25.321s
FAIL

```

stderr：

```text
(empty)
```

### linux/arm64

- 容器内复现预期退出码：1
- 容器内复现实际退出码：1

stdout：

```text
$ go test ./internal/background/ -count=1 -timeout=120s
--- FAIL: TestSchedulerStopCompletes (5.04s)
    scheduler_test.go:60: Stop after Start did not complete within 5s
--- FAIL: TestSchedulerStopCompletesAfterSeveralTicks (5.10s)
    scheduler_test.go:70: Stop after several ticks did not complete within 5s
--- FAIL: TestSchedulerStopCompletesWithLongInterval (5.04s)
    scheduler_test.go:80: Stop with a long tick interval did not complete within 5s
--- FAIL: TestSchedulerStopIsIdempotent (5.03s)
    scheduler_test.go:89: first Stop did not complete within 5s
2026/08/17 06:20:32 released 1 expired deposits: [bk_a680f55ca855fdae]
--- FAIL: TestSchedulerStopCompletesAfterTickWork (5.06s)
    scheduler_test.go:193: Stop after tick work did not complete within 5s
FAIL
FAIL	arcticexpress/internal/background	25.279s
FAIL

```

stderr：

```text
(empty)
```

## 通过条件

定向测试与全量回归在 linux/amd64、linux/arm64 双架构下均通过。
启动后的后台调度器，停止调用必须在数秒内返回：刚启动就停、跑过多轮巡检后停、以及配置很长巡检间隔时停，都不得等待下一次巡检。
重复请求停止是安全的：第二次调用同样及时返回且不得 panic；从未启动过的调度器请求停止立即返回。
调度器本身的职责不受影响：一轮巡检仍会释放超时的定金锁并提升等待队列。
容器以 SIGTERM 停机时进程正常退出（退出码 0），不再占满宽限期被 SIGKILL（退出码 137）。
不得放宽或删除既有断言，不得改测试来迁就实现。
