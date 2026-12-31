package workspace

import (
	"cmp"
	"context"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"unicode"
)

// SpringGutterKind identifies the navigation role of a Spring editor gutter marker.
type SpringGutterKind string

const (
	SpringGutterBean      SpringGutterKind = "spring-bean"
	SpringGutterInjection SpringGutterKind = "spring-injection"
	SpringGutterAOPAdvice SpringGutterKind = "spring-aop-advice"
	SpringGutterAOPTarget SpringGutterKind = "spring-aop-target"
)

// SpringNavigationTarget points to a concrete Spring bean, injection point, advice, or advised method.
type SpringNavigationTarget struct {
	Label  string
	Detail string
	File   string // Project-relative slash path
	Line   int    // Zero-based line
	Column int    // Zero-based UTF-16 column
}

// SpringGutterMarker describes one gutter icon entry on a specific line of a Java/Kotlin file.
type SpringGutterMarker struct {
	Kind    SpringGutterKind
	Line    int
	Label   string
	Targets []SpringNavigationTarget
}

// SpringBean represents a discovered Spring bean definition (stereotype class or @Bean method).
type SpringBean struct {
	Name          string
	TypeName      string
	QualifiedName string
	SuperTypes    []string
	Annotation    string // @Component, @Service, @Repository, @Controller, @RestController, @Configuration, @Bean
	MethodName    string
	Primary       bool
	File          string
	Line          int
}

// SpringInjectionPoint represents an @Autowired field, constructor parameter, or setter injection site.
type SpringInjectionPoint struct {
	Kind          string // "field", "constructor", "setter"
	OwnerClass    string
	MemberName    string
	RequiredType  string
	Qualifier     string
	File          string
	Line          int
	ResolvedBeans []SpringBean
}

// SpringMethodTarget represents a class method eligible to be advised by Spring AOP.
type SpringMethodTarget struct {
	Package     string
	ClassName   string
	MethodName  string
	Annotations []string
	File        string
	Line        int
}

// SpringAspectAdvice represents an @Aspect advice method (@Before, @After, @Around, etc.).
type SpringAspectAdvice struct {
	AspectClass  string
	MethodName   string
	AdviceKind   string // Before, After, Around, AfterReturning, AfterThrowing
	PointcutExpr string
	File         string
	Line         int
	Targets      []SpringMethodTarget
}

// SpringModel holds all discovered Spring beans, injection points, AOP advice, and cross-references.
type SpringModel struct {
	Beans      []SpringBean
	Injections []SpringInjectionPoint
	Advices    []SpringAspectAdvice
	Methods    []SpringMethodTarget
}

var (
	reSpringStereotype    = regexp.MustCompile(`@(Component|Service|Repository|Controller|RestController|Configuration)\b(?:\s*\(([^)]*)\))?`)
	reSpringBeanAnno      = regexp.MustCompile(`@Bean\b(?:\s*\(([^)]*)\))?`)
	reSpringAutowired     = regexp.MustCompile(`@(Autowired|Inject|Resource)\b(?:\s*\(([^)]*)\))?`)
	reSpringQualifier     = regexp.MustCompile(`@Qualifier\s*\(\s*"([^"]+)"\s*\)`)
	reSpringPrimary       = regexp.MustCompile(`@Primary\b`)
	reSpringAspect        = regexp.MustCompile(`@Aspect\b`)
	reSpringPointcut      = regexp.MustCompile(`@Pointcut\s*\(`)
	reSpringAdvice        = regexp.MustCompile(`@(Before|After|Around|AfterReturning|AfterThrowing)\s*\(`)
	reSpringSimpleAnno    = regexp.MustCompile(`@([A-Za-z_][A-Za-z0-9_.]*)`)
	reSpringPackage       = regexp.MustCompile(`(?m)^\s*package\s+([A-Za-z0-9_.]+)\s*;?`)
	reJavaFieldDecl       = regexp.MustCompile(`^\s*(?:(?:private|protected|public|final|volatile|transient|static)\s+)*([A-Za-z_][A-Za-z0-9_.<>,\s\[\]?]*?)\s+([A-Za-z_][A-Za-z0-9_]*)\s*(?:=|;)`)
	reJavaMethodSig       = regexp.MustCompile(`^\s*(?:(?:public|protected|private|static|final|abstract|synchronized|default|native)\s+)*(?:<[^>]+>\s+)?([A-Za-z_][A-Za-z0-9_.<>,\s\[\]?]*?)\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(([^)]*)\)`)
	reJavaConstructorSig  = regexp.MustCompile(`^\s*(?:(?:public|protected|private)\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*\(([^)]*)\)`)
	reSpringParamDecl     = regexp.MustCompile(`(?:@[A-Za-z_][A-Za-z0-9_.]*(?:\([^)]*\))?\s+)*(?:final\s+)?([A-Za-z_][A-Za-z0-9_.<>,\s\[\]?]*?)\s+([A-Za-z_][A-Za-z0-9_]*)$`)
	reSpringNamedPointcut = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_.]*)\s*\(\s*\)$`)
)

// DiscoverSpringModel scans Java and Kotlin files in root (merging unsaved overlays)
// to detect Spring beans, dependency injection points, and AOP advice cross-references.
func DiscoverSpringModel(ctx context.Context, root *Folder, overlays map[string]string) (*SpringModel, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if root == nil || root.Path == "" {
		return &SpringModel{}, nil
	}

	normalizedOverlays := make(map[string]string, len(overlays))
	for k, v := range overlays {
		rel := k
		if filepath.IsAbs(k) {
			if r, err := filepath.Rel(root.Path, k); err == nil && filepath.IsLocal(r) {
				rel = r
			} else {
				continue
			}
		}
		rel = filepath.ToSlash(filepath.Clean(rel))
		if rel != "." && rel != "" && !strings.HasPrefix(rel, "../") {
			normalizedOverlays[rel] = v
		}
	}

	var ignoreRules []gitignoreRule
	if giText, ok := normalizedOverlays[".gitignore"]; ok {
		ignoreRules = parseGitignore(giText)
	} else if data, err := os.ReadFile(filepath.Join(root.Path, ".gitignore")); err == nil {
		ignoreRules = parseGitignore(string(data))
	}

	var parsed []springParsedFile
	seen := make(map[string]bool)
	intern := newStringInterner(1024)
	readBuf := make([]byte, 0, 32<<10)

	walkErr := filepath.WalkDir(root.Path, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if p == root.Path {
			return nil
		}
		rel, err := filepath.Rel(root.Path, p)
		if err != nil {
			return nil
		}
		slashRel := filepath.ToSlash(rel)
		name := d.Name()
		if d.IsDir() {
			if sourceScanSkipDirs[name] || root.HiddenPath(slashRel) || matchesGitignore(ignoreRules, slashRel, true) {
				return filepath.SkipDir
			}
			return nil
		}
		if len(parsed) >= maxJavaDiscoveryFiles {
			return fs.SkipAll
		}
		if root.HiddenPath(slashRel) || matchesGitignore(ignoreRules, slashRel, false) {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(name))
		if ext != ".java" && ext != ".kt" {
			return nil
		}
		seen[slashRel] = true
		if overlay, ok := normalizedOverlays[slashRel]; ok {
			parsed = append(parsed, parseSpringSourceFileWithIntern(sourceScanFile{rel: slashRel, ext: ext, text: overlay}, intern))
			return nil
		}
		var data []byte
		var ok bool
		data, readBuf, ok = readBoundedFileInto(p, sourceScanMaxFileSize, readBuf)
		if !ok {
			return nil
		}
		parsed = append(parsed, parseSpringSourceFileWithIntern(sourceScanFile{rel: slashRel, ext: ext, text: string(data)}, intern))
		return nil
	})
	if walkErr != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}

	for slashRel, text := range normalizedOverlays {
		if seen[slashRel] || len(parsed) >= maxJavaDiscoveryFiles {
			continue
		}
		ext := strings.ToLower(path.Ext(slashRel))
		if ext != ".java" && ext != ".kt" {
			continue
		}
		if root.HiddenPath(slashRel) || matchesGitignore(ignoreRules, slashRel, false) {
			continue
		}
		parsed = append(parsed, parseSpringSourceFileWithIntern(sourceScanFile{rel: slashRel, ext: ext, text: text}, intern))
	}

	return buildSpringModelFromParsed(parsed), nil
}

type springParsedFile struct {
	beans      []SpringBean
	injections []SpringInjectionPoint
	advices    []SpringAspectAdvice
	methods    []SpringMethodTarget
	pointcuts  map[string]string
}

func parseSpringSourceFile(f sourceScanFile) springParsedFile {
	return parseSpringSourceFileWithIntern(f, newStringInterner(32))
}

func parseSpringSourceFileWithIntern(f sourceScanFile, intern *stringInterner) springParsedFile {
	var parsed springParsedFile
	fileRel := strings.Clone(f.rel)
	type parsedClass struct {
		pkg          string
		name         string
		isInterface  bool
		isBean       bool
		isAspect     bool
		file         string
		line         int
		superTypes   []string
		constructors []struct {
			line      int
			autowired bool
			params    string
		}
	}

	pkg := ""
	if m := reSpringPackage.FindStringSubmatch(f.text); len(m) > 1 {
		pkg = intern.intern(strings.TrimSpace(m[1]))
	}
	var pendingAnnos []string
	var current *parsedClass
	braceDepth := 0
	typeBraceDepth := 0

	finishClass := func() {
		if current == nil {
			return
		}
		// Spring 4.3+ implicit single-constructor injection on bean classes.
		if current.isBean && len(current.constructors) == 1 && !current.constructors[0].autowired {
			ctor := current.constructors[0]
			if strings.TrimSpace(ctor.params) != "" {
				for _, param := range parseSpringInjectionParams(ctor.params) {
					parsed.injections = append(parsed.injections, SpringInjectionPoint{
						Kind:         "constructor",
						OwnerClass:   current.name,
						MemberName:   intern.intern(param.name),
						RequiredType: intern.intern(param.typeName),
						Qualifier:    intern.intern(param.qualifier),
						File:         current.file,
						Line:         ctor.line,
					})
				}
			}
		}
		current = nil
	}

	rest := f.text
	for lineNum := 0; ; lineNum++ {
		var raw string
		nl := strings.IndexByte(rest, '\n')
		if nl >= 0 {
			raw = rest[:nl]
			rest = rest[nl+1:]
		} else {
			raw = rest
			rest = ""
		}
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "*") || strings.HasPrefix(trimmed, "/*") {
			if nl < 0 {
				break
			}
			continue
		}

		// Collect annotation lines and inline annotations before a declaration.
		if strings.HasPrefix(trimmed, "@") {
			pendingAnnos = append(pendingAnnos, trimmed)
			// Check if the declaration starts on the same line after annotations (e.g. `@Autowired private Foo foo;`)
			if !lineContainsDeclarationAfterAnnotation(trimmed) {
				braceDepth += countBracesOutsideStrings(trimmed)
				if nl < 0 {
					break
				}
				continue
			}
		}

		joinedAnnos := strings.Join(pendingAnnos, " ")
		if m := reJavaTypeDecl.FindStringSubmatch(trimmed); len(m) > 0 && !strings.HasPrefix(trimmed, "import ") && !strings.HasPrefix(trimmed, "package ") {
			finishClass()
			kind, name, clause := m[1], intern.intern(m[2]), m[3]
			isInterface := kind == "interface"
			superTypes := intern.internSlice(parseSpringSuperTypes(clause, f.ext == ".kt"))
			cls := &parsedClass{
				pkg:         pkg,
				name:        name,
				isInterface: isInterface,
				isAspect:    reSpringAspect.MatchString(joinedAnnos),
				file:        fileRel,
				line:        lineNum,
				superTypes:  superTypes,
			}
			if !isInterface {
				if sm := reSpringStereotype.FindStringSubmatch(joinedAnnos); len(sm) > 1 {
					cls.isBean = true
					beanName := intern.intern(extractSpringBeanName(sm[2], name))
					qualName := name
					if pkg != "" {
						qualName = pkg + "." + name
					}
					parsed.beans = append(parsed.beans, SpringBean{
						Name:          beanName,
						TypeName:      name,
						QualifiedName: qualName,
						SuperTypes:    superTypes,
						Annotation:    intern.intern("@" + sm[1]),
						Primary:       reSpringPrimary.MatchString(joinedAnnos),
						File:          fileRel,
						Line:          lineNum,
					})
				}
			}
			current = cls
			typeBraceDepth = braceDepth + 1
			pendingAnnos = nil
		} else if current != nil && braceDepth == typeBraceDepth {
			// Strip leading inline annotations from the member declaration line.
			declLine := stripLeadingAnnotations(trimmed)
			if declLine != "" && !strings.HasPrefix(declLine, "return ") && !strings.HasPrefix(declLine, "if ") {
				// 1. Check constructor declaration
				if cm := reJavaConstructorSig.FindStringSubmatch(declLine); len(cm) > 2 && cm[1] == current.name {
					isAuto := reSpringAutowired.MatchString(joinedAnnos)
					current.constructors = append(current.constructors, struct {
						line      int
						autowired bool
						params    string
					}{line: lineNum, autowired: isAuto, params: cm[2]})
					if isAuto {
						for _, param := range parseSpringInjectionParams(cm[2]) {
							parsed.injections = append(parsed.injections, SpringInjectionPoint{
								Kind:         "constructor",
								OwnerClass:   current.name,
								MemberName:   intern.intern(param.name),
								RequiredType: intern.intern(param.typeName),
								Qualifier:    intern.intern(param.qualifier),
								File:         fileRel,
								Line:         lineNum,
							})
						}
					}
					pendingAnnos = nil
				} else if mm := reJavaMethodSig.FindStringSubmatch(declLine); len(mm) > 3 && !isControlKeyword(mm[2]) && mm[2] != current.name {
					retType := intern.intern(unwrapSpringType(mm[1]))
					methodName := intern.intern(mm[2])
					paramsText := mm[3]

					// @Bean factory method
					if bm := reSpringBeanAnno.FindStringSubmatch(joinedAnnos); len(bm) > 0 && retType != "" && retType != "void" {
						beanName := intern.intern(extractSpringBeanName(bm[1], methodName))
						parsed.beans = append(parsed.beans, SpringBean{
							Name:       beanName,
							TypeName:   retType,
							Annotation: "@Bean",
							MethodName: methodName,
							Primary:    reSpringPrimary.MatchString(joinedAnnos),
							File:       fileRel,
							Line:       lineNum,
						})
						// Parameters of @Bean methods are also Spring injection points.
						for _, param := range parseSpringInjectionParams(paramsText) {
							parsed.injections = append(parsed.injections, SpringInjectionPoint{
								Kind:         "constructor",
								OwnerClass:   current.name,
								MemberName:   intern.intern(param.name),
								RequiredType: intern.intern(param.typeName),
								Qualifier:    intern.intern(param.qualifier),
								File:         fileRel,
								Line:         lineNum,
							})
						}
					}

					// @Autowired setter method
					if reSpringAutowired.MatchString(joinedAnnos) {
						qual := intern.intern(extractQualifier(joinedAnnos))
						for _, param := range parseSpringInjectionParams(paramsText) {
							q := intern.intern(param.qualifier)
							if q == "" {
								q = qual
							}
							parsed.injections = append(parsed.injections, SpringInjectionPoint{
								Kind:         "setter",
								OwnerClass:   current.name,
								MemberName:   methodName,
								RequiredType: intern.intern(param.typeName),
								Qualifier:    q,
								File:         fileRel,
								Line:         lineNum,
							})
						}
					}

					// @Pointcut named pointcut definition
					if rawArgs, ok := extractBalancedCallArgs(joinedAnnos, reSpringPointcut); ok {
						if expr := intern.intern(extractPointcutExpression(rawArgs)); expr != "" {
							if parsed.pointcuts == nil {
								parsed.pointcuts = make(map[string]string)
							}
							parsed.pointcuts[current.name+"."+methodName] = expr
							parsed.pointcuts[methodName] = expr
						}
					}

					// @Before / @After / @Around / @AfterReturning / @AfterThrowing advice
					if current.isAspect {
						if kind, rawArgs, ok := extractSpringAdviceAnnotation(joinedAnnos); ok {
							expr := intern.intern(extractPointcutExpression(rawArgs))
							parsed.advices = append(parsed.advices, SpringAspectAdvice{
								AspectClass:  current.name,
								MethodName:   methodName,
								AdviceKind:   intern.intern(kind),
								PointcutExpr: expr,
								File:         fileRel,
								Line:         lineNum,
							})
						}
					}

					// Record non-aspect methods as potential AOP targets
					if !current.isAspect && !current.isInterface {
						var methodAnnos []string
						for _, am := range reSpringSimpleAnno.FindAllStringSubmatch(joinedAnnos, -1) {
							methodAnnos = append(methodAnnos, intern.intern(simpleTypeName(am[1])))
						}
						parsed.methods = append(parsed.methods, SpringMethodTarget{
							Package:     current.pkg,
							ClassName:   current.name,
							MethodName:  methodName,
							Annotations: methodAnnos,
							File:        fileRel,
							Line:        lineNum,
						})
					}
					pendingAnnos = nil
				} else if fm := reJavaFieldDecl.FindStringSubmatch(declLine); len(fm) > 2 && reSpringAutowired.MatchString(joinedAnnos) {
					// @Autowired / @Inject / @Resource field
					reqType := intern.intern(unwrapSpringType(fm[1]))
					qual := intern.intern(extractQualifier(joinedAnnos))
					if reqType != "" {
						parsed.injections = append(parsed.injections, SpringInjectionPoint{
							Kind:         "field",
							OwnerClass:   current.name,
							MemberName:   intern.intern(fm[2]),
							RequiredType: reqType,
							Qualifier:    qual,
							File:         fileRel,
							Line:         lineNum,
						})
					}
					pendingAnnos = nil
				} else if !strings.HasPrefix(trimmed, "@") {
					pendingAnnos = nil
				}
			}
		} else if !strings.HasPrefix(trimmed, "@") {
			pendingAnnos = nil
		}

		braceDepth += countBracesOutsideStrings(trimmed)
		if current != nil && braceDepth < typeBraceDepth {
			finishClass()
			pendingAnnos = nil
		}
		if nl < 0 {
			break
		}
	}
	finishClass()
	return parsed
}

func buildSpringModelFromParsed(parsedFiles []springParsedFile) *SpringModel {
	model := &SpringModel{}
	pointcuts := make(map[string]string)

	for i := range parsedFiles {
		pf := &parsedFiles[i]
		model.Beans = append(model.Beans, pf.beans...)
		model.Injections = append(model.Injections, pf.injections...)
		model.Advices = append(model.Advices, pf.advices...)
		model.Methods = append(model.Methods, pf.methods...)
		for k, v := range pf.pointcuts {
			pointcuts[k] = v
		}
	}

	// Index beans by TypeName and SuperTypes for O(1) injection lookup instead of O(Injections * Beans).
	beansByType := make(map[string][]SpringBean, len(model.Beans)*2)
	for _, b := range model.Beans {
		if b.TypeName != "" {
			beansByType[b.TypeName] = append(beansByType[b.TypeName], b)
		}
		for _, sup := range b.SuperTypes {
			if sup != "" && sup != b.TypeName {
				beansByType[sup] = append(beansByType[sup], b)
			}
		}
	}

	// Resolve injection points -> matching Spring beans, sharing the resolved
	// slice across injections with identical (RequiredType, Qualifier) so
	// polymorphic interfaces do not cause O(Injections * Beans) memory blowup.
	type beanResolveKey struct {
		requiredType string
		qualifier    string
	}
	resolvedCache := make(map[beanResolveKey][]SpringBean, len(beansByType))
	for i := range model.Injections {
		inj := &model.Injections[i]
		candidates := beansByType[inj.RequiredType]
		if len(candidates) == 0 {
			continue
		}
		key := beanResolveKey{
			requiredType: inj.RequiredType,
			qualifier:    strings.ToLower(inj.Qualifier),
		}
		matched, ok := resolvedCache[key]
		if !ok {
			matched = resolveBeansForInjection(*inj, candidates)
			matched = matched[:len(matched):len(matched)]
			resolvedCache[key] = matched
		}
		inj.ResolvedBeans = matched
	}

	// Resolve named pointcuts and match AOP advices -> target methods.
	for i := range model.Advices {
		adv := &model.Advices[i]
		expr := resolveNamedPointcut(adv.AspectClass, adv.PointcutExpr, pointcuts)
		adv.PointcutExpr = expr
		for _, target := range model.Methods {
			if matchesSpringPointcut(expr, target) {
				adv.Targets = append(adv.Targets, target)
			}
		}
	}

	// Deterministic ordering.
	slices.SortStableFunc(model.Beans, func(a, b SpringBean) int {
		return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line), cmp.Compare(a.Name, b.Name))
	})
	slices.SortStableFunc(model.Injections, func(a, b SpringInjectionPoint) int {
		return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line), cmp.Compare(a.MemberName, b.MemberName))
	})
	slices.SortStableFunc(model.Advices, func(a, b SpringAspectAdvice) int {
		return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line), cmp.Compare(a.MethodName, b.MethodName))
	})

	return model
}

// AnalyzeSpringSources performs pure in-memory Spring bean, injection, and AOP analysis.
func AnalyzeSpringSources(files []sourceScanFile) *SpringModel {
	parsed := make([]springParsedFile, len(files))
	for i, f := range files {
		parsed[i] = parseSpringSourceFile(f)
	}
	return buildSpringModelFromParsed(parsed)
}

type cachedSpringEntry struct {
	modTime int64
	size    int64
	parsed  springParsedFile
}

// SpringIndex caches per-file parsed Spring declarations across a workspace so
// opening tabs or typing in a single Java/Kotlin file never rescans all files on disk.
type SpringIndex struct {
	scanMu sync.Mutex

	mu                sync.Mutex
	rootPath          string
	files             map[string]cachedSpringEntry
	dirty             bool
	dirtyPaths        map[string]uint64
	invalGen          uint64
	fullInvalGen      uint64
	diskGen           uint64
	cachedModel       *SpringModel
	cachedModelGen    uint64
	cachedOverlayHash uint64
	onScanStart       func() // optional test hook called during active scan outside mu
}

// NewSpringIndex creates an empty incremental Spring workspace index.
func NewSpringIndex() *SpringIndex {
	return &SpringIndex{
		files:      make(map[string]cachedSpringEntry),
		dirty:      true,
		dirtyPaths: make(map[string]uint64),
	}
}

// TrimCache drops the derived SpringModel so it can be rebuilt lazily from the
// compact per-file summaries on next demand.
func (idx *SpringIndex) TrimCache() {
	if idx == nil {
		return
	}
	idx.mu.Lock()
	idx.cachedModel = nil
	idx.mu.Unlock()
}

// Reset discards all cached per-file parses and the derived Spring model.
func (idx *SpringIndex) Reset() {
	if idx == nil {
		return
	}
	idx.mu.Lock()
	idx.invalGen++
	idx.fullInvalGen = idx.invalGen
	idx.dirty = true
	idx.files = make(map[string]cachedSpringEntry)
	idx.dirtyPaths = make(map[string]uint64)
	idx.cachedModel = nil
	idx.rootPath = ""
	idx.mu.Unlock()
}

// Invalidate marks the entire Spring index or specific project-relative paths for refresh.
func (idx *SpringIndex) Invalidate(paths ...string) {
	if idx == nil {
		return
	}
	idx.mu.Lock()
	defer idx.mu.Unlock()
	idx.invalGen++
	if len(paths) == 0 {
		idx.dirty = true
		idx.fullInvalGen = idx.invalGen
		idx.dirtyPaths = make(map[string]uint64)
		idx.cachedModel = nil
		return
	}
	if idx.dirtyPaths == nil {
		idx.dirtyPaths = make(map[string]uint64)
	}
	for _, p := range paths {
		clean := filepath.ToSlash(filepath.Clean(p))
		if clean != "" && clean != "." {
			idx.dirtyPaths[clean] = idx.invalGen
		}
	}
	idx.cachedModel = nil
}

// Model returns the resolved SpringModel for root merged with unsaved overlays.
func (idx *SpringIndex) Model(ctx context.Context, root *Folder, overlays map[string]string) (*SpringModel, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if root == nil || root.Path == "" {
		return &SpringModel{}, nil
	}
	if idx == nil {
		idx = NewSpringIndex()
	}

	normOverlays := normalizeWorkspaceOverlays(root, overlays)
	overlayHash := hashOverlays(normOverlays, ".java", ".kt")

	idx.mu.Lock()
	if idx.rootPath == root.Path && !idx.dirty && len(idx.dirtyPaths) == 0 &&
		idx.cachedModel != nil && idx.cachedModelGen == idx.diskGen && idx.cachedOverlayHash == overlayHash {
		m := idx.cachedModel
		idx.mu.Unlock()
		return m, nil
	}
	idx.mu.Unlock()

	if err := idx.ensureSynced(ctx, root); err != nil {
		return nil, err
	}

	idx.mu.Lock()
	if !idx.dirty && len(idx.dirtyPaths) == 0 && idx.cachedModel != nil && idx.cachedModelGen == idx.diskGen && idx.cachedOverlayHash == overlayHash {
		m := idx.cachedModel
		idx.mu.Unlock()
		return m, nil
	}
	parsed := make([]springParsedFile, 0, len(idx.files)+len(normOverlays))
	seen := make(map[string]bool, len(idx.files))
	for rel, entry := range idx.files {
		if text, ok := normOverlays[rel]; ok {
			seen[rel] = true
			if len(text) <= sourceScanMaxFileSize {
				ext := strings.ToLower(path.Ext(rel))
				parsed = append(parsed, parseSpringSourceFile(sourceScanFile{rel: rel, ext: ext, text: text}))
			}
			continue
		}
		parsed = append(parsed, entry.parsed)
	}
	diskGen := idx.diskGen
	idx.mu.Unlock()

	for rel, text := range normOverlays {
		if seen[rel] || len(text) > sourceScanMaxFileSize {
			continue
		}
		ext := strings.ToLower(path.Ext(rel))
		if ext != ".java" && ext != ".kt" {
			continue
		}
		if root.HiddenPath(rel) {
			continue
		}
		parsed = append(parsed, parseSpringSourceFile(sourceScanFile{rel: rel, ext: ext, text: text}))
	}

	model := buildSpringModelFromParsed(parsed)

	idx.mu.Lock()
	if idx.rootPath == root.Path && idx.diskGen == diskGen && !idx.dirty && len(idx.dirtyPaths) == 0 {
		idx.cachedModel = model
		idx.cachedModelGen = diskGen
		idx.cachedOverlayHash = overlayHash
	}
	idx.mu.Unlock()
	return model, nil
}

// MarkersForFile returns Spring gutter markers for relPath using the incremental index.
func (idx *SpringIndex) MarkersForFile(ctx context.Context, root *Folder, overlays map[string]string, relPath string) ([]SpringGutterMarker, error) {
	model, err := idx.Model(ctx, root, overlays)
	if err != nil {
		return nil, err
	}
	return SpringGutterMarkersForFile(model, relPath), nil
}

func (idx *SpringIndex) ensureSynced(ctx context.Context, root *Folder) error {
	idx.scanMu.Lock()
	defer idx.scanMu.Unlock()

	idx.mu.Lock()
	sameRoot := idx.rootPath == root.Path
	fullDirty := !sameRoot || idx.dirty
	startGen := idx.invalGen
	startFullGen := idx.fullInvalGen
	var scannedPaths map[string]uint64
	if !fullDirty && len(idx.dirtyPaths) > 0 {
		scannedPaths = make(map[string]uint64, len(idx.dirtyPaths))
		for p, gen := range idx.dirtyPaths {
			scannedPaths[p] = gen
		}
	}
	if !fullDirty && len(scannedPaths) == 0 {
		idx.mu.Unlock()
		return nil
	}
	existing := make(map[string]cachedSpringEntry, len(idx.files))
	if sameRoot {
		for k, v := range idx.files {
			existing[k] = v
		}
	}
	hook := idx.onScanStart
	idx.mu.Unlock()

	if hook != nil {
		hook()
	}

	if !fullDirty && len(scannedPaths) > 0 {
		updated := make(map[string]cachedSpringEntry, len(scannedPaths))
		removed := make([]string, 0)
		for rel := range scannedPaths {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			ext := strings.ToLower(path.Ext(rel))
			if ext != ".java" && ext != ".kt" {
				continue
			}
			absPath := filepath.Join(root.Path, filepath.FromSlash(rel))
			info, err := os.Stat(absPath)
			if err != nil || info.IsDir() || info.Size() > sourceScanMaxFileSize {
				removed = append(removed, rel)
				continue
			}
			data, err := os.ReadFile(absPath)
			if err != nil {
				removed = append(removed, rel)
				continue
			}
			updated[rel] = cachedSpringEntry{
				modTime: info.ModTime().UnixNano(),
				size:    info.Size(),
				parsed:  parseSpringSourceFile(sourceScanFile{rel: rel, ext: ext, text: string(data)}),
			}
		}
		idx.mu.Lock()
		if idx.rootPath == root.Path {
			for _, rel := range removed {
				delete(idx.files, rel)
			}
			for rel, entry := range updated {
				idx.files[rel] = entry
			}
			for rel, gen := range scannedPaths {
				if curGen, ok := idx.dirtyPaths[rel]; ok && curGen == gen {
					delete(idx.dirtyPaths, rel)
				}
			}
			if len(updated) > 0 || len(removed) > 0 {
				idx.diskGen++
				idx.cachedModel = nil
			}
		}
		idx.mu.Unlock()
		return nil
	}

	var ignoreRules []gitignoreRule
	if data, err := os.ReadFile(filepath.Join(root.Path, ".gitignore")); err == nil {
		ignoreRules = parseGitignore(string(data))
	}

	type diskCandidate struct {
		rel     string
		ext     string
		absPath string
		modTime int64
		size    int64
	}
	nextFiles := make(map[string]cachedSpringEntry, len(existing))
	var toParse []diskCandidate
	count := 0

	walkErr := filepath.WalkDir(root.Path, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if p == root.Path {
			return nil
		}
		rel, err := filepath.Rel(root.Path, p)
		if err != nil {
			return nil
		}
		slashRel := filepath.ToSlash(rel)
		name := d.Name()
		if d.IsDir() {
			if sourceScanSkipDirs[name] || root.HiddenPath(slashRel) || matchesGitignore(ignoreRules, slashRel, true) {
				return filepath.SkipDir
			}
			return nil
		}
		if count >= maxJavaDiscoveryFiles {
			return fs.SkipAll
		}
		ext := strings.ToLower(filepath.Ext(name))
		if ext != ".java" && ext != ".kt" {
			return nil
		}
		if root.HiddenPath(slashRel) || matchesGitignore(ignoreRules, slashRel, false) {
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() > sourceScanMaxFileSize {
			return nil
		}
		count++
		modTime := info.ModTime().UnixNano()
		size := info.Size()
		if prev, ok := existing[slashRel]; ok && prev.modTime == modTime && prev.size == size {
			nextFiles[slashRel] = prev
			return nil
		}
		toParse = append(toParse, diskCandidate{
			rel:     slashRel,
			ext:     ext,
			absPath: p,
			modTime: modTime,
			size:    size,
		})
		return nil
	})
	if walkErr != nil && ctx.Err() != nil {
		return ctx.Err()
	}

	if len(toParse) > 0 {
		results := make([]cachedSpringEntry, len(toParse))
		valid := make([]bool, len(toParse))
		workers := min(4, max(1, runtime.NumCPU()))
		if workers > len(toParse) {
			workers = len(toParse)
		}
		ch := make(chan int, len(toParse))
		for i := range toParse {
			ch <- i
		}
		close(ch)
		var wg sync.WaitGroup
		wg.Add(workers)
		for w := 0; w < workers; w++ {
			go func() {
				defer wg.Done()
				readBuf := make([]byte, 0, 32<<10)
				intern := newStringInterner(1024)
				for i := range ch {
					if ctx.Err() != nil {
						return
					}
					c := toParse[i]
					var data []byte
					var ok bool
					data, readBuf, ok = readBoundedFileInto(c.absPath, sourceScanMaxFileSize, readBuf)
					if !ok {
						continue
					}
					results[i] = cachedSpringEntry{
						modTime: c.modTime,
						size:    c.size,
						parsed:  parseSpringSourceFileWithIntern(sourceScanFile{rel: c.rel, ext: c.ext, text: string(data)}, intern),
					}
					valid[i] = true
				}
			}()
		}
		wg.Wait()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		for i, ok := range valid {
			if ok {
				nextFiles[toParse[i].rel] = results[i]
			}
		}
	}

	idx.mu.Lock()
	if idx.fullInvalGen == startFullGen {
		idx.rootPath = root.Path
		idx.files = nextFiles
		idx.dirty = false
		for p, gen := range idx.dirtyPaths {
			if gen <= startGen {
				delete(idx.dirtyPaths, p)
			}
		}
		idx.diskGen++
		idx.cachedModel = nil
	}
	idx.mu.Unlock()
	return nil
}

// SpringGutterMarkersForFile computes all Spring bean, injection, and AOP gutter icons for relPath.
func SpringGutterMarkersForFile(model *SpringModel, relPath string) []SpringGutterMarker {
	if model == nil || relPath == "" {
		return nil
	}
	targetFile := filepath.ToSlash(filepath.Clean(relPath))
	var markers []SpringGutterMarker

	// 1. Bean declarations in this file -> navigate to injection points.
	for _, bean := range model.Beans {
		if bean.File != targetFile {
			continue
		}
		var targets []SpringNavigationTarget
		for _, inj := range model.Injections {
			for _, resolved := range inj.ResolvedBeans {
				if resolved.File == bean.File && resolved.Line == bean.Line && resolved.Name == bean.Name {
					targets = append(targets, SpringNavigationTarget{
						Label:  inj.OwnerClass + "." + inj.MemberName,
						Detail: inj.File,
						File:   inj.File,
						Line:   inj.Line,
					})
					break
				}
			}
		}
		if len(targets) == 0 {
			// Still expose the bean marker navigating to self / bean overview if no injections yet,
			// or only when injected. Showing bean marker with self fallback lets developers identify Spring beans.
			targets = []SpringNavigationTarget{{
				Label:  bean.Annotation + " " + bean.Name,
				Detail: bean.TypeName,
				File:   bean.File,
				Line:   bean.Line,
			}}
		}
		markers = append(markers, SpringGutterMarker{
			Kind:    SpringGutterBean,
			Line:    bean.Line,
			Label:   "Spring Bean " + bean.Name,
			Targets: targets,
		})
	}

	// 2. Injection points in this file -> navigate to bean definitions.
	injByLine := make(map[int][]SpringNavigationTarget)
	for _, inj := range model.Injections {
		if inj.File != targetFile || len(inj.ResolvedBeans) == 0 {
			continue
		}
		for _, bean := range inj.ResolvedBeans {
			label := bean.TypeName
			if bean.MethodName != "" {
				label = bean.MethodName + "() → " + bean.TypeName
			}
			t := SpringNavigationTarget{
				Label:  label + " (" + bean.Annotation + ")",
				Detail: bean.File,
				File:   bean.File,
				Line:   bean.Line,
			}
			if !slices.Contains(injByLine[inj.Line], t) {
				injByLine[inj.Line] = append(injByLine[inj.Line], t)
			}
		}
	}
	for line, targets := range injByLine {
		markers = append(markers, SpringGutterMarker{
			Kind:    SpringGutterInjection,
			Line:    line,
			Label:   "Navigate to Spring Bean",
			Targets: targets,
		})
	}

	// 3. AOP Advice methods in this file -> navigate to advised target methods.
	for _, adv := range model.Advices {
		if adv.File != targetFile || len(adv.Targets) == 0 {
			continue
		}
		targets := make([]SpringNavigationTarget, 0, len(adv.Targets))
		for _, m := range adv.Targets {
			targets = append(targets, SpringNavigationTarget{
				Label:  m.ClassName + "." + m.MethodName + "()",
				Detail: m.File,
				File:   m.File,
				Line:   m.Line,
			})
		}
		markers = append(markers, SpringGutterMarker{
			Kind:    SpringGutterAOPAdvice,
			Line:    adv.Line,
			Label:   "@" + adv.AdviceKind + " advises methods",
			Targets: targets,
		})
	}

	// 4. Advised target methods in this file -> navigate to advising @Aspect advice methods.
	advisedByLine := make(map[int][]SpringNavigationTarget)
	for _, adv := range model.Advices {
		for _, m := range adv.Targets {
			if m.File != targetFile {
				continue
			}
			t := SpringNavigationTarget{
				Label:  "@" + adv.AdviceKind + " " + adv.AspectClass + "." + adv.MethodName + "()",
				Detail: adv.File,
				File:   adv.File,
				Line:   adv.Line,
			}
			if !slices.Contains(advisedByLine[m.Line], t) {
				advisedByLine[m.Line] = append(advisedByLine[m.Line], t)
			}
		}
	}
	for line, targets := range advisedByLine {
		markers = append(markers, SpringGutterMarker{
			Kind:    SpringGutterAOPTarget,
			Line:    line,
			Label:   "Advised by Spring AOP",
			Targets: targets,
		})
	}

	slices.SortStableFunc(markers, func(a, b SpringGutterMarker) int {
		return cmp.Or(cmp.Compare(a.Line, b.Line), cmp.Compare(a.Kind, b.Kind))
	})
	return markers
}

func resolveBeansForInjection(inj SpringInjectionPoint, beans []SpringBean) []SpringBean {
	var matched []SpringBean
	for _, b := range beans {
		typeMatch := b.TypeName == inj.RequiredType || slices.Contains(b.SuperTypes, inj.RequiredType)
		if !typeMatch {
			continue
		}
		if inj.Qualifier != "" && !strings.EqualFold(b.Name, inj.Qualifier) && !strings.EqualFold(b.TypeName, inj.Qualifier) {
			continue
		}
		matched = append(matched, b)
	}
	if len(matched) > 1 {
		var primaries []SpringBean
		for _, b := range matched {
			if b.Primary {
				primaries = append(primaries, b)
			}
		}
		if len(primaries) > 0 {
			return primaries
		}
	}
	return matched
}

type springParam struct {
	typeName  string
	name      string
	qualifier string
}

func parseSpringInjectionParams(paramsText string) []springParam {
	paramsText = strings.TrimSpace(paramsText)
	if paramsText == "" {
		return nil
	}
	// Split parameters at top-level commas (outside <> and ()).
	var parts []string
	depthAngle, depthParen := 0, 0
	start := 0
	for i, r := range paramsText {
		switch r {
		case '<':
			depthAngle++
		case '>':
			if depthAngle > 0 {
				depthAngle--
			}
		case '(':
			depthParen++
		case ')':
			if depthParen > 0 {
				depthParen--
			}
		case ',':
			if depthAngle == 0 && depthParen == 0 {
				parts = append(parts, paramsText[start:i])
				start = i + 1
			}
		}
	}
	parts = append(parts, paramsText[start:])

	var out []springParam
	for _, raw := range parts {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		qual := extractQualifier(raw)
		m := reSpringParamDecl.FindStringSubmatch(raw)
		if len(m) < 3 {
			continue
		}
		typeName := unwrapSpringType(m[1])
		if typeName == "" || isJavaPrimitiveType(typeName) {
			continue
		}
		out = append(out, springParam{
			typeName:  typeName,
			name:      m[2],
			qualifier: qual,
		})
	}
	return out
}

func unwrapSpringType(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	// Unwrap List<T>, Set<T>, Collection<T>, Optional<T>, ObjectProvider<T>, Provider<T>
	if lt := strings.IndexByte(raw, '<'); lt >= 0 {
		if gt := strings.LastIndexByte(raw, '>'); gt > lt {
			outer := simpleTypeName(strings.TrimSpace(raw[:lt]))
			inner := strings.TrimSpace(raw[lt+1 : gt])
			switch outer {
			case "List", "Set", "Collection", "Optional", "ObjectProvider", "Provider":
				inner = strings.TrimPrefix(inner, "? extends ")
				return unwrapSpringType(inner)
			case "Map":
				if comma := strings.LastIndexByte(inner, ','); comma >= 0 {
					return unwrapSpringType(inner[comma+1:])
				}
			}
			return outer
		}
	}
	raw = strings.TrimSuffix(raw, "[]")
	return simpleTypeName(raw)
}

func simpleTypeName(s string) string {
	s = strings.TrimSpace(s)
	if dot := strings.LastIndexByte(s, '.'); dot >= 0 {
		s = s[dot+1:]
	}
	return strings.TrimSpace(s)
}

func isJavaPrimitiveType(t string) bool {
	switch t {
	case "boolean", "byte", "short", "int", "long", "float", "double", "char", "void", "String":
		return true
	default:
		return false
	}
}

func extractSpringBeanName(args, fallback string) string {
	if quoted := extractAllQuotedStrings(args); len(quoted) > 0 && strings.TrimSpace(quoted[0]) != "" {
		return strings.TrimSpace(quoted[0])
	}
	return lowerFirstRune(fallback)
}

func lowerFirstRune(s string) string {
	if s == "" {
		return ""
	}
	runes := []rune(s)
	runes[0] = unicode.ToLower(runes[0])
	return string(runes)
}

func extractQualifier(s string) string {
	if m := reSpringQualifier.FindStringSubmatch(s); len(m) > 1 {
		return strings.TrimSpace(m[1])
	}
	return ""
}

func extractPointcutExpression(args string) string {
	args = strings.TrimSpace(args)
	if args == "" {
		return ""
	}
	// Prefer pointcut= or value= named arg if present.
	if strings.Contains(args, "=") {
		reNamed := regexp.MustCompile(`(?:pointcut|value)\s*=\s*"([^"]+)"`)
		if m := reNamed.FindStringSubmatch(args); len(m) > 1 {
			return strings.TrimSpace(m[1])
		}
	}
	if quoted := extractAllQuotedStrings(args); len(quoted) > 0 {
		return strings.TrimSpace(quoted[0])
	}
	return ""
}

func resolveNamedPointcut(aspectClass, expr string, pointcuts map[string]string) string {
	expr = strings.TrimSpace(expr)
	if m := reSpringNamedPointcut.FindStringSubmatch(expr); len(m) > 1 {
		ref := m[1]
		if resolved, ok := pointcuts[aspectClass+"."+ref]; ok {
			return resolved
		}
		if resolved, ok := pointcuts[ref]; ok {
			return resolved
		}
		if dot := strings.LastIndexByte(ref, '.'); dot >= 0 {
			if resolved, ok := pointcuts[ref[dot+1:]]; ok {
				return resolved
			}
		}
	}
	return expr
}

func matchesSpringPointcut(expr string, target SpringMethodTarget) bool {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return false
	}
	// 1. @annotation(com.example.Audited) or @annotation(Audited)
	if inner, ok := extractBalancedFuncCall(expr, "@annotation"); ok {
		wantAnno := simpleTypeName(strings.TrimSpace(inner))
		return slices.Contains(target.Annotations, wantAnno)
	}
	// 2. within(com.example.service..*) or within(UserService)
	if inner, ok := extractBalancedFuncCall(expr, "within"); ok {
		return matchSpringClassPattern(strings.TrimSpace(inner), target.Package, target.ClassName)
	}
	// 3. execution(modifiers? returnType declaringType.methodName(params))
	if inner, ok := extractBalancedFuncCall(expr, "execution"); ok {
		sig := strings.TrimSpace(inner)
		if paren := strings.IndexByte(sig, '('); paren >= 0 {
			sig = strings.TrimSpace(sig[:paren])
		}
		fields := strings.Fields(sig)
		if len(fields) == 0 {
			return false
		}
		targetExpr := fields[len(fields)-1]
		dot := strings.LastIndexByte(targetExpr, '.')
		if dot < 0 {
			return matchSpringGlob(targetExpr, target.MethodName)
		}
		classPattern := targetExpr[:dot]
		methodPattern := targetExpr[dot+1:]
		if !matchSpringGlob(methodPattern, target.MethodName) {
			return false
		}
		return matchSpringClassPattern(classPattern, target.Package, target.ClassName)
	}
	return false
}

func extractBalancedCallArgs(text string, re *regexp.Regexp) (string, bool) {
	loc := re.FindStringIndex(text)
	if loc == nil {
		return "", false
	}
	return readBalancedParens(text, loc[1]-1)
}

func extractSpringAdviceAnnotation(text string) (kind, args string, ok bool) {
	loc := reSpringAdvice.FindStringSubmatchIndex(text)
	if len(loc) < 4 {
		return "", "", false
	}
	kind = text[loc[2]:loc[3]]
	args, ok = readBalancedParens(text, loc[1]-1)
	return kind, args, ok
}

func extractBalancedFuncCall(text, name string) (string, bool) {
	idx := strings.Index(text, name)
	if idx < 0 {
		return "", false
	}
	openIdx := idx + len(name)
	for openIdx < len(text) && (text[openIdx] == ' ' || text[openIdx] == '\t') {
		openIdx++
	}
	if openIdx >= len(text) || text[openIdx] != '(' {
		return "", false
	}
	return readBalancedParens(text, openIdx)
}

func readBalancedParens(text string, openParenIdx int) (string, bool) {
	if openParenIdx < 0 || openParenIdx >= len(text) || text[openParenIdx] != '(' {
		return "", false
	}
	depth := 1
	inStr := false
	for i := openParenIdx + 1; i < len(text); i++ {
		ch := text[i]
		if ch == '"' && (i == 0 || text[i-1] != '\\') {
			inStr = !inStr
			continue
		}
		if inStr {
			continue
		}
		if ch == '(' {
			depth++
		} else if ch == ')' {
			depth--
			if depth == 0 {
				return text[openParenIdx+1 : i], true
			}
		}
	}
	return "", false
}

const maxSpringRegexCacheEntries = 1024

var (
	springRegexCacheMu sync.RWMutex
	springRegexCache   = make(map[string]*regexp.Regexp)
)

func compileSpringRegexCached(expr string) (*regexp.Regexp, bool) {
	springRegexCacheMu.RLock()
	r, ok := springRegexCache[expr]
	springRegexCacheMu.RUnlock()
	if ok {
		return r, r != nil
	}
	compiled, err := regexp.Compile(expr)
	if err != nil {
		compiled = nil
	}
	springRegexCacheMu.Lock()
	if len(springRegexCache) >= maxSpringRegexCacheEntries {
		clear(springRegexCache)
	}
	springRegexCache[expr] = compiled
	springRegexCacheMu.Unlock()
	return compiled, compiled != nil
}

func matchSpringClassPattern(pattern, pkg, className string) bool {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" || pattern == "*" || pattern == "..*" || pattern == ".." {
		return true
	}
	fqn := className
	if pkg != "" {
		fqn = pkg + "." + className
	}
	if !strings.Contains(pattern, ".") {
		return matchSpringGlob(pattern, className)
	}
	// Convert AspectJ `..` (zero or more package segments) and `*` wildcards to regex.
	var re strings.Builder
	re.WriteByte('^')
	for i := 0; i < len(pattern); i++ {
		if i+2 <= len(pattern) && pattern[i:i+2] == ".." {
			re.WriteString(`(?:.*\.)?`)
			i++
			continue
		}
		switch pattern[i] {
		case '*':
			re.WriteString(`[^.]*`)
		case '.':
			re.WriteString(`\.`)
		case '+':
			// Subtype wildcard in AspectJ
			re.WriteString(`.*`)
		default:
			re.WriteString(regexp.QuoteMeta(string(pattern[i])))
		}
	}
	re.WriteByte('$')
	compiled, ok := compileSpringRegexCached(re.String())
	if !ok {
		return false
	}
	return compiled.MatchString(fqn) || compiled.MatchString(className)
}

func matchSpringGlob(pattern, value string) bool {
	if pattern == "*" || pattern == "" {
		return true
	}
	var re strings.Builder
	re.WriteByte('^')
	for _, r := range pattern {
		if r == '*' {
			re.WriteString(".*")
		} else {
			re.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	re.WriteByte('$')
	compiled, ok := compileSpringRegexCached(re.String())
	if !ok {
		return false
	}
	return compiled.MatchString(value)
}

func lineContainsDeclarationAfterAnnotation(line string) bool {
	stripped := stripLeadingAnnotations(line)
	return stripped != ""
}

func stripLeadingAnnotations(line string) string {
	s := strings.TrimSpace(line)
	for strings.HasPrefix(s, "@") {
		i := 1
		for i < len(s) && (unicode.IsLetter(rune(s[i])) || unicode.IsDigit(rune(s[i])) || s[i] == '_' || s[i] == '.') {
			i++
		}
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i < len(s) && s[i] == '(' {
			depth := 1
			inStr := false
			i++
			for i < len(s) && depth > 0 {
				if s[i] == '"' && (i == 0 || s[i-1] != '\\') {
					inStr = !inStr
				} else if !inStr {
					if s[i] == '(' {
						depth++
					} else if s[i] == ')' {
						depth--
					}
				}
				i++
			}
		}
		s = strings.TrimSpace(s[i:])
	}
	return s
}

var (
	reJavaTypeDecl   = regexp.MustCompile(`(?:^|\s)(?:public\s+|protected\s+|private\s+|abstract\s+|final\s+|sealed\s+|open\s+|internal\s+|data\s+)*(class|interface)\s+([A-Za-z_][A-Za-z0-9_]*)(?:<[^>]*>)?\s*([^{;]*)`)
	reJavaImplements = regexp.MustCompile(`\bimplements\s+([^;{]+)`)
	reJavaExtends    = regexp.MustCompile(`\bextends\s+([^;{]+)`)
	reQuotedString   = regexp.MustCompile(`"([^"]*)"|'([^']*)'`)
)

func extractAllQuotedStrings(s string) []string {
	var out []string
	for _, m := range reQuotedString.FindAllStringSubmatch(s, -1) {
		if m[1] != "" || strings.Contains(m[0], `""`) {
			out = append(out, m[1])
		} else {
			out = append(out, m[2])
		}
	}
	return out
}

func parseSpringSuperTypes(clause string, isKotlin bool) []string {
	var out []string
	addList := func(s string) {
		depth := 0
		var clean strings.Builder
		for _, r := range s {
			switch r {
			case '<':
				depth++
			case '>':
				if depth > 0 {
					depth--
				}
			default:
				if depth == 0 {
					clean.WriteRune(r)
				}
			}
		}
		for _, part := range strings.Split(clean.String(), ",") {
			part = strings.TrimSpace(part)
			if idx := strings.IndexAny(part, " ("); idx >= 0 {
				part = part[:idx]
			}
			if dot := strings.LastIndex(part, "."); dot >= 0 {
				part = part[dot+1:]
			}
			if part != "" && part != "extends" && part != "implements" {
				out = append(out, part)
			}
		}
	}
	if isKotlin {
		if idx := strings.Index(clause, ":"); idx >= 0 {
			rest := clause[idx+1:]
			if whereIdx := strings.Index(rest, " where "); whereIdx >= 0 {
				rest = rest[:whereIdx]
			}
			addList(rest)
		}
		return out
	}
	for _, re := range []*regexp.Regexp{reJavaImplements, reJavaExtends} {
		if m := re.FindStringSubmatch(clause); len(m) > 1 {
			sub := m[1]
			if other := strings.Index(sub, " implements "); other >= 0 {
				sub = sub[:other]
			}
			if other := strings.Index(sub, " extends "); other >= 0 {
				sub = sub[:other]
			}
			addList(sub)
		}
	}
	return out
}

func isControlKeyword(s string) bool {
	switch s {
	case "if", "for", "while", "switch", "catch", "synchronized", "return", "new", "throw", "super", "this":
		return true
	}
	return false
}

func countBracesOutsideStrings(line string) int {
	delta := 0
	inSingle, inDouble, escaped := false, false, false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' && (inSingle || inDouble) {
			escaped = true
			continue
		}
		if c == '\'' && !inDouble {
			inSingle = !inSingle
			continue
		}
		if c == '"' && !inSingle {
			inDouble = !inDouble
			continue
		}
		if inSingle || inDouble {
			continue
		}
		if c == '/' && i+1 < len(line) && line[i+1] == '/' {
			break
		}
		if c == '{' {
			delta++
		} else if c == '}' {
			delta--
		}
	}
	return delta
}
