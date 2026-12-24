package architecture

// Analytics read-side sensors (ADR 0006, estate rule: a projector reads ONLY
// its own context's topic and never calls a sibling over REST or MCP).
//
//   - TestAnalyticsReadSideImportsNoOLTPOrSiblingClient: the files of the read
//     side (the two binaries, the reports adapter, the analytical store and the
//     projector's consumer and decoder) import nothing from the domain, the
//     application layer, the OLTP Postgres, MQTT or telegram adapters, the
//     outbox or the in-memory doubles. The read side is derived from events,
//     never from the transactional core or a sibling's API.
//   - TestAnalyticsReadSideNamesOnlyItsOwnAnalyticsTopics: no string literal of
//     those files names a warehouse.* topic other than this context's analytics
//     twin and its dead-letter topic: never `.events`, never a sibling's.
//   - TestAnalyticsSensorBites proves both detectors flag what they must.

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	archgo "github.com/arch-go/arch-go/api"
	"github.com/arch-go/arch-go/api/configuration"
)

// analyticsRoots are the read side's non-test sources, relative to the repo
// root (this package sits two levels below it).
func analyticsFiles(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, root := range []string{"cmd/asrs-projector", "cmd/asrs-reports", "internal/adapters/inbound/reportshttp",
		"internal/adapters/outbound/analyticsstore", "internal/analytics", "analytics"} {
		out = append(out, goFilesUnder(t, filepath.Join("..", "..", root), false)...)
	}
	matches, err := filepath.Glob(filepath.Join("..", "..", "internal", "adapters", "inbound", "kafka", "analytics_*.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range matches {
		if !strings.HasSuffix(m, "_test.go") {
			out = append(out, m)
		}
	}
	return out
}

// forbiddenAnalyticsImportSuffixes are the import-path tails the read side must
// never use.
func forbiddenAnalyticsImportSuffixes() []string {
	return []string{
		"/internal/domain", "/internal/application", "/internal/adapters/outbound/postgres", "/internal/adapters/outbound/outbox",
		"/internal/adapters/outbound/events", "/internal/adapters/outbound/memory", "/internal/adapters/mqtt", "/internal/adapters/telegram",
	}
}

// forbiddenAnalyticsImports lists "file:line imports path" for each import of
// a forbidden package (or below it).
func forbiddenAnalyticsImports(filename string, src any) ([]string, error) {
	f, err := parser.ParseFile(token.NewFileSet(), filename, src, parser.ImportsOnly)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, imp := range f.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			return nil, err
		}
		for _, suffix := range forbiddenAnalyticsImportSuffixes() {
			if strings.HasSuffix(path, suffix) || strings.Contains(path, suffix+"/") {
				out = append(out, filename+" imports "+path)
			}
		}
	}
	return out, nil
}

var topicLiteralRE = regexp.MustCompile(`"(warehouse\.[a-z0-9-]+\.[a-z0-9.-]+)"`)

// ownTopics are the only topics the read side may name: this context's analytics
// twin and the projector's dead-letter topic.
func ownTopics() []string {
	return []string{"warehouse.asrs-control.analytics", "warehouse.asrs-control.analytics.dlq"}
}

// foreignTopics lists the warehouse.* topic literals of src that are not one of
// ownTopics.
func foreignTopics(src string) []string {
	var out []string
	for _, m := range topicLiteralRE.FindAllStringSubmatch(src, -1) {
		if !slices.Contains(ownTopics(), m[1]) {
			out = append(out, m[1])
		}
	}
	return out
}

func TestAnalyticsReadSideImportsNoOLTPOrSiblingClient(t *testing.T) {
	files := analyticsFiles(t)
	if len(files) < 10 {
		t.Fatalf("the read side's sources were not found (%d files)", len(files))
	}
	for _, f := range files {
		found, err := forbiddenAnalyticsImports(f, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range found {
			t.Errorf("the analytics read side must not import the OLTP core or a sibling client: %s", v)
		}
	}
}

func TestAnalyticsReadSideNamesOnlyItsOwnAnalyticsTopics(t *testing.T) {
	sawOwn := false
	for _, f := range analyticsFiles(t) {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, topic := range foreignTopics(string(b)) {
			t.Errorf("%s names the topic %q: a projector reads only warehouse.asrs-control.analytics", f, topic)
		}
		sawOwn = sawOwn || strings.Contains(string(b), `"warehouse.asrs-control.analytics"`)
	}
	if !sawOwn {
		t.Error("no read-side file names warehouse.asrs-control.analytics: the topic sensor is not looking at the consumer")
	}
}

func TestAnalyticsSensorBites(t *testing.T) {
	bad := "package x\n\nimport (\n\t\"fmt\"\n\n\t\"github.com/IQVO/asrs-control/internal/application/usecases\"\n\td \"github.com/IQVO/asrs-control/internal/adapters/outbound/postgres\"\n\t_ \"github.com/IQVO/asrs-control/internal/adapters/mqtt\"\n)\n"
	found, err := forbiddenAnalyticsImports("x.go", bad)
	if err != nil || len(found) != 3 {
		t.Fatalf("findings = %v, %v; want the application, postgres and mqtt imports", found, err)
	}
	ok := "package x\n\nimport (\n\t\"fmt\"\n\n\t\"github.com/IQVO/asrs-control/internal/analytics/report\"\n\t\"github.com/IQVO/asrs-control/internal/adapters/kafka/cloudevents\"\n)\n"
	if found, err := forbiddenAnalyticsImports("y.go", ok); err != nil || len(found) != 0 {
		t.Fatalf("a clean file was flagged: %v, %v", found, err)
	}
	got := foreignTopics(`const a = "warehouse.material-flow-control.analytics"; const b = "warehouse.asrs-control.events"; const c = "warehouse.asrs-control.analytics"; const d = "warehouse.asrs-control.analytics.dlq"`)
	if len(got) != 2 || got[0] != "warehouse.material-flow-control.analytics" || got[1] != "warehouse.asrs-control.events" {
		t.Fatalf("foreign topics = %v: a sibling's topic and this context's own .events are both foreign to the projector", got)
	}
}

// internal/analytics/report is pure: it imports no other internal package, so
// the OLTP model can never leak into the projection (ADR 0006).
func TestAnalyticsReportImportsNoOtherInternalPackage(t *testing.T) {
	rule := &configuration.DependenciesRule{
		Package:             "**.internal.analytics.**",
		ShouldOnlyDependsOn: &configuration.Dependencies{Internal: []string{"**.internal.analytics.**"}},
	}
	assertPass(t, archgo.CheckArchitecture(configuration.Load(modulePath), configuration.Config{DependenciesRules: []*configuration.DependenciesRule{rule}}))
}

// Nothing of the transactional core imports the analytics read model: the read
// side is derived from events and is imported only by its own adapters and
// binaries.
func TestTransactionalCoreDoesNotImportTheAnalyticsReadModel(t *testing.T) {
	var rules []*configuration.DependenciesRule
	for _, pkg := range []string{"**.internal.domain.**", "**.internal.application.**"} {
		rules = append(rules, &configuration.DependenciesRule{
			Package:            pkg,
			ShouldNotDependsOn: &configuration.Dependencies{Internal: []string{"**.internal.analytics.**", "**.internal.adapters.outbound.analyticsstore.**", "**.internal.adapters.inbound.reportshttp.**"}},
		})
	}
	assertPass(t, archgo.CheckArchitecture(configuration.Load(modulePath), configuration.Config{DependenciesRules: rules}))
}
