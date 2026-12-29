<div dir="rtl" align="center">

  <img src="assets/gograft.svg" alt="شخصية Go تحوّل الأكواد متعددة اللغات إلى وحدات Go نظيفة ومعيارية" width="440" />

  <h1>gograft</h1>
  <p><strong>إطار عمل مدعوم بالذكاء الاصطناعي وموثق بالأدلة لتحديث التطبيقات القديمة إلى لغة Go بأمان وبشكل تدريجي.</strong></p>
  <p>لا يقوم <code>gograft</code> بترجمة الكود بشكل أعمى؛ بل ينسّق عملية الترحيل، ويلتقط السلوك الفعلي للنظام، ويتحقق من تطبيق Go عبر إعادة التشغيل السلوكي والاختبار التفاضلي، ويضبط التحول في بيئة الإنتاج. يكتب المهندسون أو وكلاء الذكاء الاصطناعي كود Go، بينما يجعل <code>gograft</code> الترحيل قابلاً للقياس والتحقق.</p>

  <p>
    <a href="https://github.com/mohammedrefaat/gograft/actions/workflows/ci.yml"><img src="https://github.com/mohammedrefaat/gograft/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
    <a href="https://go.dev/"><img src="https://img.shields.io/badge/Go-1.27.5%2B-00ADD8?logo=go" alt="Go 1.27.5+" /></a>
    <a href="LICENSE"><img src="https://img.shields.io/badge/%D8%A7%D9%84%D8%AA%D8%B1%D8%AE%D9%8A%D8%B5-Apache--2.0-6C7CFF.svg" alt="Apache 2.0" /></a>
    <a href="https://github.com/mohammedrefaat/gograft/releases"><img src="https://img.shields.io/github/v/release/mohammedrefaat/gograft?color=34D399" alt="الإصدار" /></a>
    <a href="https://github.com/mohammedrefaat/gograft/stargazers"><img src="https://img.shields.io/github/stars/mohammedrefaat/gograft?style=flat&logo=github&color=F59E0B" alt="نجوم GitHub" /></a>
    <a href="https://www.npmjs.com/package/gograft"><img src="https://img.shields.io/npm/v/gograft?logo=npm&color=CB3837" alt="npm" /></a>
    <a href="https://www.npmjs.com/package/gograft"><img src="https://img.shields.io/npm/dm/gograft?logo=npm&color=34D399" alt="تنزيلات npm" /></a>
  </p>

  <p>
    <a href="#البدء-السريع-5-دقائق">البدء السريع</a> ·
    <a href="docs/features.md">المزايا وحالات الاستخدام</a> ·
    <a href="docs/install.md">التثبيت</a> ·
    <a href="docs/roadmap.md">خارطة الطريق</a> ·
    <a href="docs/USER_GUIDE.md">دليل المستخدم</a> ·
    <a href="STATUS.md">الحالة (33/33)</a> ·
    <a href="SECURITY.md">الأمان</a>
  </p>

  <p>
    <strong>اللغات:</strong>
    <a href="README.md">English</a> ·
    <a href="README.ar.md">العربية</a>
  </p>

  <br />
  <img src="assets/demo-workflow.svg" alt="عرض توضيحي لعملية التسجيل وإعادة التشغيل والتحقق في gograft" width="760" />

</div>

---

<div dir="rtl">

## لماذا الترحيل التدريجي؟

| إعادة الكتابة الشاملة عالية المخاطر | الترحيل التدريجي (`gograft`) |
| :--- | :--- |
| استبدال كامل المشروع دفعة واحدة | الترحيل وحدةً بـوحدة أو دالةً ساخنةً تلو الأخرى |
| اكتشاف الأعطال والتراجعات في بيئة الإنتاج | مطابقة الحالات المسجلة ومدخلات Fuzzing قبل تحويل المسار |
| ضياع سياق العمل داخل محادثات مؤقتة | حفظ الحالة في 10 مراحل موثقة داخل `.gograft/` |
| افتراض التطابق لمجرد نجاح اختبارات عامة | أدلة تطابق صريحة مربوطة بمتجهات الاختبار وأرقام Commit |
| منح وكلاء الذكاء الاصطناعي صلاحيات نشر مطلقة | أوامر الإطلاق (`approve`, `promote`, `lift`) بيد الإنسان فقط |

> [!IMPORTANT]
> **التطابق له حدود واضحة.** يُزعم التطابق **فقط للمدخلات المسجلة والمرصودة والمختبرة عبر Fuzzing**، وليس للمسارات غير المختبرة.

---

## أهم 5 قدرات

1. **تخطيط موجات الاعتماديات:** تحليل مشاريع Go وPython وTypeScript وJavaScript وRuby وترتيبها طوبولوجياً في موجات ترحيل (`analyze`, `status`).
2. **التسجيل المعزول وتنقيح الأسرار:** التقاط المدخلات والمخرجات والآثار الجانبية مع كشف الحقول المتغيرة وتنقيح الأسرار في الذاكرة قبل الحفظ (`record`).
3. **إعادة التشغيل الحتمية والتحقق السلوكي:** إعادة تشغيل الحالات بالتوازي مرتبةً حسب `case_id` (`replay`, `diff` — مقارنة `stdout` و`stderr` مطابقاً و`exit_code` افتراضياً لـ CLI، و`http_contract` لـ HTTP)، واختبار fuzz تفاضلي حقيقي ضد الأصل والهدف (`fuzz --target` مع `--promote-findings` منقّح)، وقياس أداء مقارن للطرفين (`bench --target`)، وتحليل أداء فعلي (`profile` عبر Python `cProfile` وNode `--cpu-prof` وGo `pprof`).
4. **بوابات الجودة المربوطة بـ Commit:** تشغيل فحوصات `build` و`format` و`vet` و`staticcheck` و`race` و`govulncheck` و`replay` و`error_paths` و`api_compat` (`gate`).
5. **بوابة Strangler وSidecars للـ Hot-Path وMCP:** توجيه تدريجي مع Shadow Mode ومفتاح إيقاف فوري `KILL_SWITCH=1`، وSidecars بلغة Go عبر stdio JSON-RPC، و15 أداة MCP آمنة (`mcp`، بما فيها `audit_code` للقراءة فقط).

راجع [docs/features.md](docs/features.md) للتفاصيل وحالات الاستخدام.

---

## البدء السريع (5 دقائق)

### 1. التثبيت

**الخيار أ — سكربتات التثبيت الموثقة ([GitHub Releases](https://github.com/mohammedrefaat/gograft/releases)):**
```bash
# Linux / macOS (يتحقق من توقيع Cosign وبصمة SHA-256)
curl -fsSL https://raw.githubusercontent.com/mohammedrefaat/gograft/main/packaging/install.sh | bash
```
```powershell
# Windows PowerShell (يتحقق من توقيع Cosign وبصمة SHA-256)
irm https://raw.githubusercontent.com/mohammedrefaat/gograft/main/packaging/install.ps1 | iex
```
راجع [docs/install.md](docs/install.md) لخطوات التحقق اليدوي ونموذج الثقة للإصدارات.

**الخيار ب — عبر أداة Go (`Go 1.27.5+`):**
```bash
go install github.com/mohammedrefaat/gograft/cmd/gograft@latest
```

**الخيار ج — عبر npm (`Node.js 18+`، يتحقق من بصمة SHA-256):**
```bash
npm install -g gograft
# أو التشغيل مباشرةً دون تثبيت عالمي:
npx gograft version
```

تحقق من التثبيت:
```bash
gograft version && gograft doctor
```

### 2. تشغيل العرض التوضيحي المستقل (5 دقائق)

جرّب خدمة التسعير المكتوبة بلغة Python في [`demo/quickstart/`](demo/quickstart/) — دون أي اعتماديات خارجية:

```bash
# تشغيل آلي كامل (تهيئة، تسجيل 5 حالات، بناء نسخة Go، إعادة التشغيل والمقارنة)
bash demo/quickstart/run_quickstart.sh
```

أو نفّذ الخطوات يدوياً (الدليل الكامل في [docs/quickstart.md](docs/quickstart.md)):

```bash
WORK_DIR=$(mktemp -d) && cp -r demo/quickstart/. "$WORK_DIR/" && cd "$WORK_DIR"
gograft init --source=python --name=pricing-service .
gograft analyze --source=python --dir=.

# الطرفية 1: تشغيل خدمة Python الأصلية
PORT=8081 python3 python/app.py

# الطرفية 2: تسجيل حالات المسار السليم ومسارات الخطأ (trap)
gograft record --unit=pricing --kind=happy --url=http://127.0.0.1:8081/health --dir=.
gograft record --unit=pricing --kind=happy --curl='curl -X POST http://127.0.0.1:8081/quote -H "Content-Type: application/json" -d "{\"sku\":\"WIDGET-1\",\"qty\":3}"' --dir=.
gograft record --unit=pricing --kind=trap --curl='curl -X POST http://127.0.0.1:8081/quote -H "Content-Type: application/json" -d "{\"sku\":\"WIDGET-1\",\"qty\":0}"' --dir=.

# الطرفية 3: تشغيل نسخة Go
PORT=8082 go run ./go

# الطرفية 2: إعادة التشغيل والتحقق من التطابق
gograft replay --unit=pricing --target=http://127.0.0.1:8082 --dir=.
gograft diff --unit=pricing --target=http://127.0.0.1:8082 --dir=.
```

### 3. سير العمل اليدوي مقابل المدعوم بالذكاء الاصطناعي

- **سير العمل اليدوي:** يكتب المهندسون كود Go مباشرةً، ويشغّلون `replay` و`diff` و`gate`، ويتحكمون في `approve` و`promote` و`lift`.
- **سير العمل المدعوم بالذكاء الاصطناعي (MCP):** شغّل `gograft setup` لتسجيل خادم MCP ذي 15 أداة عبر `stdio` (`gograft mcp`) مع Claude Code أو Cursor أو Codex أو Gemini أو OpenCode. يتلقى الوكيل بيانات وصفية منقّحة للوحدة وفروقات الاختبار، ويكتب كود Go ضمن النطاق، ويشغّل `verify_diff` و`run_gate` — بينما تبقى أوامر `approve` و`promote` و`lift` وتوجيه الحركة **أوامر CLI بيد الإنسان فقط**. راجع [docs/quickstart.md](docs/quickstart.md).

---

## اللغات المدعومة

| اللغة / البيئة | المحوّل (Adapter) | التسجيل من الاختبارات (`--from-tests`) | Sidecar للـ Hot-Path (`bridge`) | ملاحظات |
| :--- | :--- | :--- | :--- | :--- |
| **Go** | `adapters/source/golang` | `go test` | غير مطلوب (Go أصلي) | `gograft modernize` ينشئ `legacy/` و`modern/` |
| **Python** | `adapters/source/python` | `pytest` | Stdio JSON-RPC (موصى به) | مكتبات C-Shared تجريبية بسبب قيود GIL |
| **TypeScript** | `adapters/source/typescript` | `jest` / `vitest` | Stdio JSON-RPC | يدعم ESM وCommonJS |
| **JavaScript** | `adapters/source/javascript` | `jest` / `vitest` | Stdio JSON-RPC | خدمات Node.js وأدوات CLI |
| **Ruby** | `adapters/source/ruby` | `rspec` / `minitest` | Stdio JSON-RPC | تطبيقات Rails وSinatra وRack وعمال Sidekiq |

---

## المعمارية

```mermaid
flowchart LR
    A["1. التحليل والتخطيط<br/>(موجات الاعتماديات)"] --> B["2. التسجيل المعزول<br/>وتنقيح الأسرار"]
    B --> C["3. تنفيذ الوحدة أو<br/>الـ Hot-Path بـ Go"]
    C --> D["4. إعادة التشغيل<br/>وبوابة الجودة"]
    D -->|فروقات| C
    D -->|أدلة موثقة| E["5. وضع Shadow<br/>(حركة حية)"]
    E --> F["6. اعتماد وترقية<br/>بيد الإنسان (CLI)"]
    F --> G["7. إزالة النظام القديم"]
```

- **محلي بالكامل بدون Telemetry:** تُحفظ جميع الحالات والأدلة في `.gograft/` (والأقفال المؤقتة في `.gograft/local/` المستثنى من Git).
- **حماية MCP:** الخادم `gograft mcp` يتيح 15 أداة للوكلاء عبر `stdio`، بينما تبقى أوامر `approve` و`promote` و`lift` و`shadow` محصورة بالـ CLI البشري فقط.

---

## قياسات الأداء (Benchmarks)

نتائج قابلة لإعادة الإنتاج من مجلد `demo/real-world/` ([دراسات الحالة الكاملة](docs/real-world.md)):

| دراسة الحالة | نوع الحمل (Workload) | التطابق | زمن الاستجابة p50 | التحسن |
| :--- | :--- | :---: | :---: | :---: |
| **Node.js REST API** (`typicode/json-server`) | 5 نقاط نهاية HTTP مختلطة (`/health`, `/items`, `POST /items`, 404) | 100% (9/9) | `0.368 ms` ← `0.266 ms` | **أسرع بـ 1.38x** (`+41.7%` req/s) |
| **Python Task Worker** | مهام CLI على مستوى العملية (`calc_stats`, `hash_payload`, `filter_records`) | 100% (8/8) | `84.159 ms` ← `14.796 ms` | **أسرع بـ 5.69x** (`+472%` tasks/s) |

**المنهجية والشفافية وإعادة الإنتاج:**
- **البيئة المسجلة:** Windows (`x86_64`/`amd64`)، Node.js `v26.12.1`، Python `3.15.2`، Go `go1.26+` وقت القياس (`go1.27.5+` مطلوب لبناء `gograft`). لم تُسجَّل مواصفات المعالج والذاكرة (CPU/RAM) أو الانحراف المعياري في ملفات `raw_bench_*.json` التاريخية.
- **نطاق المقارنة وزمن بدء التشغيل:**
  - Node.js ([`bench.js`](demo/real-world/node-rest-api/bench.js)): طلبات HTTP متسلسلة من طرف إلى طرف ضد خادم محلي يعمل مسبقاً (لا يشمل زمن بدء العملية)؛ `20` طلب إحماء، و`500` طلب مقاس. إعادة التجربة: `make demo-node`.
  - Python ([`bench.py`](demo/real-world/python-worker/bench.py)): تشغيل على مستوى العملية (`subprocess.run`) **يشمل زمن بدء العملية** في كل تكرار؛ `5` تشغيلات إحماء، و`200` استدعاء Python و`200` استدعاء Go في الملفات المسجلة (`bench.py` يستخدم `1,000` افتراضياً لـ Go عند إعادة التشغيل). إعادة التجربة: `make demo-python`.
- **البيانات الخام والسكربتات:** [`node-rest-api/RESULTS.md`](demo/real-world/node-rest-api/RESULTS.md) ([`raw_bench_node.json`](demo/real-world/node-rest-api/raw_bench_node.json), [`raw_bench_go.json`](demo/real-world/node-rest-api/raw_bench_go.json)) · [`python-worker/RESULTS.md`](demo/real-world/python-worker/RESULTS.md) ([`raw_bench_python.json`](demo/real-world/python-worker/raw_bench_python.json), [`raw_bench_go.json`](demo/real-world/python-worker/raw_bench_go.json)).
- **تنبيه مهم:** هذه قياسات محلية تاريخية لهذه الأحمال والبيئات المحددة فقط، وليست ضمانات أداء مستقلة لكل تطبيق. راجع [docs/real-world.md](docs/real-world.md) لإجراء القياس القابل لإعادة الإنتاج.

---

## مقارنة مع الأدوات المشابهة

يحل `gograft` مشكلة مختلفة عن أدوات تحويل الكود (AST Transformation): فهو يدير **سير عمل الترحيل وإثبات التطابق السلوكي**، بينما يكتب المطور أو وكيل الذكاء الاصطناعي كود Go.

| الأداة | التركيز الأساسي | تعدد اللغات | التطابق السلوكي وإعادة التشغيل | إدارة Cutover وبوابات الجودة |
| :--- | :--- | :---: | :---: | :---: |
| **gograft** | **إدارة سير الترحيل وإثبات التطابق السلوكي** | ✅ (Go, Python, TS, JS, Ruby ← Go) | ✅ تسجيل معزول، إعادة تشغيل، Target Fuzz، Shadow | ✅ دورة حياة من 10 حالات + اعتماد بشري |
| **OpenRewrite** | إعادة هيكلة الكود آلياً عبر AST (Java وغيرها) | ❌ (داخل نفس اللغة) | ❌ يعتمد على الاختبارات الموجودة | ❌ |
| **Grit (GritQL)** | بحث وتحويل هيكلي للكود | ⚠️ قواعد لكل لغة | ❌ | ❌ |
| **ast-grep** | بحث وتعديل سريع مبني على AST | ⚠️ قواعد لكل لغة | ❌ | ❌ |
| **Sourcery** | تحسين ومراجعة كود Python/JS آلياً | ❌ | ❌ | ❌ |

---

## حدود الأمان (Security Boundaries)

- **Linux Namespaces (المستوى 1 — الأقوى):** على Linux يستخدم `internal/sandbox` مساحات أسماء النواة (`unshare`/cgroups) لعزل الشبكة والملفات والعمليات.
- **macOS وWindows (المستوى 2 — Best-Effort):** على macOS وWindows يكون العزل على مستوى العمليات بأفضل جهد ممكن (تقييد متغيرات البيئة، مجلدات مؤقتة، مهلة زمنية، حماية Loopback) — ولا يضمن عزل الشبكة على مستوى النواة. يُنصح بـ Linux أو حاويات CI للعزل الصارم.
- **تعطيل الشبكة افتراضياً:** الوصول إلى الشبكة معطل افتراضياً أثناء التسجيل وبناء الـ Sidecars (`--allow-network` للتفعيل الصريح).
- **حدود التنقيح (Redaction):** التنقيح في الذاكرة يزيل الأنماط المعروفة للأسرار قبل الكتابة في `.gograft/cases/` و`.gograft/reports/` (المستثنى من Git عبر `gograft init`) ومخرجات الطرفية، لكنه **لا يضمن منع تسرب كل أنواع البيانات الحساسة** غير القياسية أو المخصصة.
- **التحقق Fail-Closed (`v0.2.2`):** تفرض أوامر التحقق التنفيذ الفعلي عبر `internal/origrunner/` (ADR-011) وتفشل صراحةً عند غياب المدخلات أو الأهداف أو المشغلات دون إرجاع بيانات تقديرية. يقيس `bench` الطرفين أو Go فقط عند عدم تحديد الأصل؛ وينفذ `fuzz` فحصاً تفاضلياً مع حفظ `--promote-findings` المنقّح؛ ويشغّل `profile` أدوات `cProfile` و`--cpu-prof` و`pprof` الحقيقية؛ ويعيد `lift` التحقق في نسخة معزولة (`F8`)؛ ويفرض `gate`/`verify`/`approve` نظافة الشجرة وبصمة `HEAD` الفعلية (`F9`, `P1.6`)؛ وتم إعادة ربط `gograft go` / MCP `hotpath` بكلٍ من `diff` و`fuzz` و`bench` و`gate` الحقيقية (`P1.7`، مع بقاء `EnableShadow` بنمط fail-closed — شغّل `gograft shadow` منفصلاً). تتطلب الأدلة `profile_version: "1.2.0"` لكلٍ من `replay` و`full`، وتم إصلاح جميع نتائج التدقيق الحرجة (`A-01`–`A-10`).

راجع [SECURITY.md](SECURITY.md) لنموذج التهديدات الكامل.

---

## التوثيق

- [المزايا وحالات الاستخدام](docs/features.md) · [خارطة الطريق (v0.2.2+)](docs/roadmap.md)
- [دليل التثبيت والتحقق عبر Cosign](docs/install.md) · [التحزيم والإصدارات](docs/packaging.md)
- [دليل المستخدم](docs/USER_GUIDE.md) · [Sidecars للـ Hot-Path](docs/hotpath.md) · [ترحيل التطبيقات الكاملة](docs/whole-apps.md)
- [المعمارية](docs/architecture.md) · [الفخاخ الدلالية](docs/pitfalls.md) · [الأسئلة الشائعة](docs/faq.md) · [الخصوصية](docs/privacy.md)
- [STATUS.md](STATUS.md) · [CHANGELOG.md](CHANGELOG.md) · [CONTRIBUTING.md](CONTRIBUTING.md) · [GOVERNANCE.md](GOVERNANCE.md) · [الترخيص (Apache-2.0)](LICENSE)

---

<p align="center">صُنع بالكثير من ❤️ و ☕ في القاهرة.</p>

</div>
