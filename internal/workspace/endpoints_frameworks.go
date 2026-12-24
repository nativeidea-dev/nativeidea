package workspace

import (
	"path"
	"regexp"
	"strings"
)

// --- Shared Metadata, Path Params, Doc Comments & DTO Extraction ---

var (
	rePathBraceParam = regexp.MustCompile(`\{([A-Za-z_][A-Za-z0-9_]*)(?::[^}]+)?\}`)
	rePathColonParam = regexp.MustCompile(`/:([A-Za-z_][A-Za-z0-9_]*)`)
	rePathAngleParam = regexp.MustCompile(`<(?:([A-Za-z_][A-Za-z0-9_]*):)?([A-Za-z_][A-Za-z0-9_]*)>`)
	reNextDynamicSeg = regexp.MustCompile(`^\[\.\.\.([^\]]+)\]$|^\[([^\]]+)\]$`)
	reCodePortHint   = regexp.MustCompile(`(?:ListenAndServe\s*\(\s*":(\d{2,5})"|\.listen\s*\(\s*(\d{2,5})\b|(?:uvicorn\.run|app\.run)\s*\([^)]*\bport\s*=\s*(\d{2,5})\b)`)
	reEnvPortLine    = regexp.MustCompile(`(?m)^\s*(?:SERVER_PORT|PORT)\s*=\s*["']?(\d{2,5})["']?`)
	reInlineJavaAnno = regexp.MustCompile(`@[A-Za-z0-9_]+(?:\([^)]*\))?\s*`)
)

func extractPathParams(routePath string) []EndpointParam {
	var params []EndpointParam
	seen := make(map[string]bool)
	add := func(name, typeName string) {
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		if typeName == "" {
			typeName = "string"
		}
		params = append(params, EndpointParam{
			Name:     name,
			In:       "path",
			Type:     typeName,
			Required: true,
		})
	}
	for _, m := range rePathBraceParam.FindAllStringSubmatch(routePath, -1) {
		add(m[1], "string")
	}
	for _, m := range rePathColonParam.FindAllStringSubmatch(routePath, -1) {
		add(m[1], "string")
	}
	for _, m := range rePathAngleParam.FindAllStringSubmatch(routePath, -1) {
		t := m[1]
		if t == "" {
			t = "string"
		}
		add(m[2], t)
	}
	return params
}

// extractLeadingDocComment scans upward from lineNum (skipping annotations/decorators)
// to extract Javadoc/KDoc/JSDoc /** ... */, // ..., or # ... documentation comments.
func extractLeadingDocComment(lines []string, lineNum int) (summary, description string) {
	if lineNum <= 0 || lineNum >= len(lines) {
		return "", ""
	}
	i := lineNum - 1
	// Skip decorators/annotations immediately above the declaration.
	for i >= 0 {
		t := strings.TrimSpace(lines[i])
		if t == "" || strings.HasPrefix(t, "@") || strings.HasPrefix(t, "#[") {
			i--
			continue
		}
		break
	}
	if i < 0 {
		return "", ""
	}
	trimmed := strings.TrimSpace(lines[i])
	var collected []string

	switch {
	case strings.HasSuffix(trimmed, "*/"):
		for j := i; j >= 0 && i-j < 40; j-- {
			l := strings.TrimSpace(lines[j])
			isStart := strings.HasPrefix(l, "/*")
			l = strings.TrimSuffix(l, "*/")
			l = strings.TrimPrefix(l, "/**")
			l = strings.TrimPrefix(l, "/*")
			l = strings.TrimLeft(l, "* \t")
			l = strings.TrimSpace(l)
			if l != "" && !strings.HasPrefix(l, "@param") && !strings.HasPrefix(l, "@return") {
				collected = append(collected, l)
			}
			if isStart {
				break
			}
		}
		reverseStrings(collected)
	case strings.HasPrefix(trimmed, "//"):
		for j := i; j >= 0 && i-j < 25; j-- {
			l := strings.TrimSpace(lines[j])
			if !strings.HasPrefix(l, "//") {
				break
			}
			l = strings.TrimSpace(strings.TrimPrefix(l, "//"))
			if l != "" {
				collected = append(collected, l)
			}
		}
		reverseStrings(collected)
	case strings.HasPrefix(trimmed, "#"):
		for j := i; j >= 0 && i-j < 25; j-- {
			l := strings.TrimSpace(lines[j])
			if !strings.HasPrefix(l, "#") || strings.HasPrefix(l, "#[") {
				break
			}
			l = strings.TrimSpace(strings.TrimPrefix(l, "#"))
			if l != "" {
				collected = append(collected, l)
			}
		}
		reverseStrings(collected)
	}

	if len(collected) == 0 {
		return "", ""
	}
	description = strings.Join(collected, "\n")
	summary = collected[0]
	if dot := strings.Index(summary, ". "); dot > 0 {
		summary = summary[:dot+1]
	}
	return summary, description
}

func extractPythonDocstring(lines []string, defLine int) (summary, description string) {
	for i := defLine + 1; i < len(lines) && i <= defLine+4; i++ {
		t := strings.TrimSpace(lines[i])
		if t == "" {
			continue
		}
		quote := ""
		if strings.HasPrefix(t, `"""`) {
			quote = `"""`
		} else if strings.HasPrefix(t, `'''`) {
			quote = `'''`
		} else {
			return "", ""
		}
		rest := strings.TrimPrefix(t, quote)
		if end := strings.Index(rest, quote); end >= 0 {
			s := strings.TrimSpace(rest[:end])
			return s, s
		}
		var parts []string
		if s := strings.TrimSpace(rest); s != "" {
			parts = append(parts, s)
		}
		for j := i + 1; j < len(lines) && j < i+20; j++ {
			l := strings.TrimSpace(lines[j])
			if end := strings.Index(l, quote); end >= 0 {
				if before := strings.TrimSpace(l[:end]); before != "" {
					parts = append(parts, before)
				}
				break
			}
			if l != "" {
				parts = append(parts, l)
			}
		}
		if len(parts) == 0 {
			return "", ""
		}
		return parts[0], strings.Join(parts, "\n")
	}
	return "", ""
}

func reverseStrings(s []string) {
	for i, j := 0, len(s)-1; i < j; i, j = i+1, j-1 {
		s[i], s[j] = s[j], s[i]
	}
}

// --- DTO / Struct / Interface / Pydantic Type Extraction ---

var (
	reJavaRecordDecl   = regexp.MustCompile(`\brecord\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(([^)]*)\)`)
	reKotlinDataClass  = regexp.MustCompile(`\bdata\s+class\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(([^)]*)\)`)
	reJavaSimpleClass  = regexp.MustCompile(`\bclass\s+([A-Za-z_][A-Za-z0-9_]*)\b`)
	reJavaFieldSimple  = regexp.MustCompile(`^\s*(?:private|protected|public)?\s*(?:final\s+)?([A-Za-z_][A-Za-z0-9_.<>\[\]?]*)\s+([A-Za-z_][A-Za-z0-9_]*)\s*(?:=[^;]+)?;`)
	reGoStructStart    = regexp.MustCompile(`^\s*type\s+([A-Za-z_][A-Za-z0-9_]*)\s+struct\s*\{`)
	reGoStructField    = regexp.MustCompile(`^\s*([A-Z][A-Za-z0-9_]*)\s+([*\[\]A-Za-z0-9_.]+)(?:\s+` + "`" + `([^` + "`" + `]+)` + "`" + `)?`)
	reGoJSONTag        = regexp.MustCompile(`json:"([^"]*)"`)
	reTSInterfaceStart = regexp.MustCompile(`(?:export\s+)?(?:interface|class)\s+([A-Za-z_][A-Za-z0-9_]*)(?:<[^>]*>)?\s*(?:extends\s+[^{]+)?\{`)
	reTSTypeAliasObj   = regexp.MustCompile(`(?:export\s+)?type\s+([A-Za-z_][A-Za-z0-9_]*)\s*=\s*\{`)
	reTSPropField      = regexp.MustCompile(`^\s*(?:readonly\s+|public\s+|private\s+)?([A-Za-z_$][A-Za-z0-9_$]*)(\?)?\s*:\s*([^;=,]+)`)
	rePyModelClass     = regexp.MustCompile(`^\s*class\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(([^)]*(?:BaseModel|Schema|TypedDict|Model)[^)]*)\)\s*:`)
	rePyModelField     = regexp.MustCompile(`^\s+([A-Za-z_][A-Za-z0-9_]*)\s*:\s*([^=#\n]+)(?:=\s*([^#\n]+))?`)
)

func extractDTOTypes(f endpointSourceFile) map[string][]EndpointField {
	dtos := make(map[string][]EndpointField)
	switch f.ext {
	case ".java", ".kt":
		extractJVMModelDTOs(f.text, dtos)
	case ".go":
		extractGoStructDTOs(f.text, dtos)
	case ".ts", ".tsx", ".js", ".jsx", ".mts", ".mjs":
		extractTSInterfaceDTOs(f.text, dtos)
	case ".py":
		extractPythonModelDTOs(f.text, dtos)
	}
	if len(dtos) == 0 {
		return nil
	}
	return dtos
}

func extractJVMModelDTOs(text string, dtos map[string][]EndpointField) {
	// Java records: record CreateOrder(String itemId, int quantity)
	for _, m := range reJavaRecordDecl.FindAllStringSubmatch(text, -1) {
		name, params := m[1], m[2]
		var fields []EndpointField
		for _, part := range splitEndpointTopLevelCommas(params) {
			part = strings.TrimSpace(reSpringSimpleAnno.ReplaceAllString(part, ""))
			toks := strings.Fields(part)
			if len(toks) >= 2 {
				fields = append(fields, EndpointField{
					Name:     toks[len(toks)-1],
					Type:     toks[len(toks)-2],
					Required: true,
				})
			}
		}
		if len(fields) > 0 {
			dtos[name] = fields
		}
	}
	// Kotlin data classes: data class CreateOrder(val itemId: String, val qty: Int = 1)
	for _, m := range reKotlinDataClass.FindAllStringSubmatch(text, -1) {
		name, params := m[1], m[2]
		var fields []EndpointField
		for _, part := range splitEndpointTopLevelCommas(params) {
			part = strings.TrimSpace(part)
			part = strings.TrimPrefix(strings.TrimPrefix(part, "val "), "var ")
			colonIdx := strings.IndexByte(part, ':')
			if colonIdx <= 0 {
				continue
			}
			fname := strings.TrimSpace(part[:colonIdx])
			rest := strings.TrimSpace(part[colonIdx+1:])
			required := true
			if eq := strings.IndexByte(rest, '='); eq >= 0 {
				rest = strings.TrimSpace(rest[:eq])
				required = false
			}
			if strings.HasSuffix(rest, "?") {
				required = false
				rest = strings.TrimSuffix(rest, "?")
			}
			if fname != "" && rest != "" {
				fields = append(fields, EndpointField{Name: fname, Type: rest, Required: required})
			}
		}
		if len(fields) > 0 {
			dtos[name] = fields
		}
	}
	// Plain Java POJO/DTO classes
	lines := strings.Split(text, "\n")
	curClass := ""
	braceDepth := 0
	classDepth := 0
	for _, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if cm := reJavaSimpleClass.FindStringSubmatch(trimmed); len(cm) > 1 && curClass == "" && !strings.Contains(trimmed, "Controller") {
			curClass = cm[1]
			classDepth = braceDepth + 1
		} else if curClass != "" && braceDepth == classDepth {
			if fm := reJavaFieldSimple.FindStringSubmatch(trimmed); len(fm) > 2 {
				ftype, fname := fm[1], fm[2]
				if ftype != "return" && ftype != "static" && !strings.Contains(trimmed, "(") {
					dtos[curClass] = append(dtos[curClass], EndpointField{Name: fname, Type: ftype})
				}
			}
		}
		braceDepth += countBracesOutsideStrings(trimmed)
		if curClass != "" && braceDepth < classDepth {
			curClass = ""
		}
	}
}

func extractGoStructDTOs(text string, dtos map[string][]EndpointField) {
	lines := strings.Split(text, "\n")
	curStruct := ""
	braceDepth := 0
	structDepth := 0
	for _, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if sm := reGoStructStart.FindStringSubmatch(trimmed); len(sm) > 1 {
			curStruct = sm[1]
			structDepth = braceDepth + 1
		} else if curStruct != "" && braceDepth == structDepth {
			if fm := reGoStructField.FindStringSubmatch(trimmed); len(fm) > 2 {
				fname, ftype, tag := fm[1], fm[2], fm[3]
				jsonName := fname
				required := true
				if tm := reGoJSONTag.FindStringSubmatch(tag); len(tm) > 1 {
					parts := strings.Split(tm[1], ",")
					if parts[0] == "-" {
						continue
					}
					if parts[0] != "" {
						jsonName = parts[0]
					}
					for _, opt := range parts[1:] {
						if opt == "omitempty" {
							required = false
						}
					}
				}
				dtos[curStruct] = append(dtos[curStruct], EndpointField{
					Name:     jsonName,
					Type:     ftype,
					Required: required,
				})
			}
		}
		braceDepth += countBracesOutsideStrings(trimmed)
		if curStruct != "" && braceDepth < structDepth {
			curStruct = ""
		}
	}
}

func extractTSInterfaceDTOs(text string, dtos map[string][]EndpointField) {
	lines := strings.Split(text, "\n")
	curName := ""
	braceDepth := 0
	typeDepth := 0
	for _, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if curName == "" {
			if m := reTSInterfaceStart.FindStringSubmatch(trimmed); len(m) > 1 && !strings.Contains(m[1], "Controller") {
				curName = m[1]
				typeDepth = braceDepth + 1
			} else if m := reTSTypeAliasObj.FindStringSubmatch(trimmed); len(m) > 1 {
				curName = m[1]
				typeDepth = braceDepth + 1
			}
		} else if braceDepth == typeDepth {
			if !strings.Contains(trimmed, "(") {
				if fm := reTSPropField.FindStringSubmatch(trimmed); len(fm) > 3 {
					fname, opt, ftype := fm[1], fm[2], strings.TrimSpace(fm[3])
					if fname != "return" && fname != "constructor" {
						dtos[curName] = append(dtos[curName], EndpointField{
							Name:     fname,
							Type:     ftype,
							Required: opt == "",
						})
					}
				}
			}
		}
		braceDepth += countBracesOutsideStrings(trimmed)
		if curName != "" && braceDepth < typeDepth {
			curName = ""
		}
	}
}

func extractPythonModelDTOs(text string, dtos map[string][]EndpointField) {
	lines := strings.Split(text, "\n")
	curClass := ""
	classIndent := 0
	for _, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(raw) - len(strings.TrimLeft(raw, " \t"))
		if cm := rePyModelClass.FindStringSubmatch(raw); len(cm) > 1 {
			curClass = cm[1]
			classIndent = indent
			continue
		}
		if curClass != "" {
			if indent <= classIndent {
				curClass = ""
				continue
			}
			if strings.HasPrefix(trimmed, "def ") || strings.HasPrefix(trimmed, "class ") || strings.HasPrefix(trimmed, "@") {
				continue
			}
			if fm := rePyModelField.FindStringSubmatch(raw); len(fm) > 2 {
				fname := fm[1]
				ftype := strings.TrimSpace(fm[2])
				defVal := strings.TrimSpace(fm[3])
				dtos[curClass] = append(dtos[curClass], EndpointField{
					Name:     fname,
					Type:     ftype,
					Required: defVal == "" && !strings.Contains(ftype, "Optional"),
				})
			}
		}
	}
}

func splitEndpointTopLevelCommas(s string) []string {
	var out []string
	depth := 0
	start := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(', '<', '[', '{':
			depth++
		case ')', '>', ']', '}':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	return out
}

func hasBalancedSignatureParens(sig string) bool {
	open := strings.IndexByte(sig, '(')
	if open < 0 {
		return false
	}
	depth := 0
	inSingle, inDouble, escaped := false, false, false
	for i := open; i < len(sig); i++ {
		c := sig[i]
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
		if c == '(' {
			depth++
		} else if c == ')' {
			depth--
			if depth == 0 {
				return true
			}
		}
	}
	return false
}

func extractBalancedParensContent(sig string) string {
	open := strings.IndexByte(sig, '(')
	if open < 0 {
		return ""
	}
	depth := 0
	inSingle, inDouble, escaped := false, false, false
	for i := open; i < len(sig); i++ {
		c := sig[i]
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
		if c == '(' {
			depth++
		} else if c == ')' {
			depth--
			if depth == 0 {
				return sig[open+1 : i]
			}
		}
	}
	return ""
}

// --- Spring WebFlux, Spring Client, Spring WebSocket, JAX-RS, Micronaut/Quarkus, Ktor ---

var (
	reSpringConsumes     = regexp.MustCompile(`consumes\s*=\s*(?:\{[^}]*\}|"([^"]+)")`)
	reSpringProduces     = regexp.MustCompile(`produces\s*=\s*(?:\{[^}]*\}|"([^"]+)")`)
	reSpringParamAnno    = regexp.MustCompile(`@(PathVariable|RequestParam|RequestHeader|CookieValue|RequestBody|PathParam|QueryParam|HeaderParam|CookieParam)(?:\s*\(([^)]*)\))?`)
	reSpringParamName    = regexp.MustCompile(`(?:value|name)\s*=\s*"([^"]+)"`)
	reSpringParamDefault = regexp.MustCompile(`defaultValue\s*=\s*"([^"]*)"`)
	reSpringParamReq     = regexp.MustCompile(`required\s*=\s*(true|false)`)
	reWebFluxRoute       = regexp.MustCompile(`\b(GET|POST|PUT|DELETE|PATCH|HEAD|OPTIONS)\s*\(\s*"([^"]+)"\s*(?:,\s*([A-Za-z0-9_.:]+))?`)
	reSpringFeignClient  = regexp.MustCompile(`@FeignClient\s*\(([^)]*)\)`)
	reSpringFeignURL     = regexp.MustCompile(`url\s*=\s*"([^"]+)"`)
	reSpringHttpExchange = regexp.MustCompile(`@(HttpExchange|GetExchange|PostExchange|PutExchange|DeleteExchange|PatchExchange)\s*(?:\(([^)]*)\))?`)
	reSpringClientCall   = regexp.MustCompile(`\b(?:webClient|restClient)\s*\.\s*(get|post|put|delete|patch|head|options)\s*\(\s*\)\s*\.\s*uri\s*\(\s*"([^"]+)"`)
	reSpringRestTemplate = regexp.MustCompile(`\brestTemplate\s*\.\s*(getForObject|getForEntity|postForObject|postForEntity|put|delete|patchForObject|exchange)\s*\(\s*"([^"]+)"`)
	reSpringMessageMap   = regexp.MustCompile(`@(MessageMapping|SubscribeMapping|ServerEndpoint)\s*\(([^)]*)\)`)
	reSpringWSHandler    = regexp.MustCompile(`\.addHandler\s*\([^,]+,\s*"([^"]+)"`)
	reJAXRSPath          = regexp.MustCompile(`@Path\s*\(\s*"([^"]*)"\s*\)`)
	reJAXRSMethod        = regexp.MustCompile(`@(GET|POST|PUT|DELETE|PATCH|HEAD|OPTIONS)\b`)
	reJAXRSMedia         = regexp.MustCompile(`@(Consumes|Produces)\s*\(([^)]*)\)`)
	reMicronautCtrl      = regexp.MustCompile(`@Controller\s*(?:\(\s*"([^"]*)"\s*\))?`)
	reMicronautMethod    = regexp.MustCompile(`@(Get|Post|Put|Delete|Patch|Head|Options)\s*(?:\(([^)]*)\))?`)
	reKtorRouteBlock     = regexp.MustCompile(`\broute\s*\(\s*"([^"]+)"\s*\)\s*\{`)
	reKtorMethod         = regexp.MustCompile(`\b(get|post|put|delete|patch|head|options|webSocket)\s*\(\s*"([^"]*)"\s*\)`)
)

func parseSpringMethodParamsAndBody(sigLine string) ([]EndpointParam, *EndpointBody) {
	rawParams := extractBalancedParensContent(sigLine)
	if rawParams == "" {
		return nil, nil
	}
	var params []EndpointParam
	var body *EndpointBody
	for _, seg := range splitEndpointTopLevelCommas(rawParams) {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		am := reSpringParamAnno.FindStringSubmatch(seg)
		if len(am) == 0 {
			continue
		}
		anno, args := am[1], am[2]
		// Strip annotations to find type and var name.
		clean := strings.TrimSpace(reSpringParamAnno.ReplaceAllString(seg, ""))
		clean = strings.TrimSpace(reInlineJavaAnno.ReplaceAllString(clean, ""))
		clean = strings.TrimPrefix(clean, "final ")
		toks := strings.Fields(clean)
		var paramType, varName string
		if len(toks) >= 2 {
			// Kotlin style `name: Type` vs Java style `Type name`
			if strings.HasSuffix(toks[0], ":") {
				varName = strings.TrimSuffix(toks[0], ":")
				paramType = toks[1]
			} else {
				paramType = toks[len(toks)-2]
				varName = toks[len(toks)-1]
			}
		} else if len(toks) == 1 && strings.Contains(toks[0], ":") {
			varName, paramType, _ = strings.Cut(toks[0], ":")
		}
		if anno == "RequestBody" {
			body = &EndpointBody{
				ContentType: "application/json",
				TypeName:    strings.TrimSuffix(paramType, "?"),
			}
			continue
		}
		in := "query"
		required := true
		switch anno {
		case "PathVariable", "PathParam":
			in = "path"
		case "RequestParam", "QueryParam":
			in = "query"
		case "RequestHeader", "HeaderParam":
			in = "header"
		case "CookieValue", "CookieParam":
			in = "cookie"
		}
		name := varName
		if nm := reSpringParamName.FindStringSubmatch(args); len(nm) > 1 {
			name = nm[1]
		} else if q := extractFirstQuotedString(args); q != "" && !strings.Contains(args, "=") {
			name = q
		}
		defVal := ""
		if dm := reSpringParamDefault.FindStringSubmatch(args); len(dm) > 1 {
			defVal = dm[1]
			required = false
		}
		if rm := reSpringParamReq.FindStringSubmatch(args); len(rm) > 1 {
			required = rm[1] == "true"
		}
		if name != "" {
			params = append(params, EndpointParam{
				Name:     name,
				In:       in,
				Type:     paramType,
				Required: required,
				Default:  defVal,
			})
		}
	}
	return params, body
}

func parseSpringReturnType(sigLine string, isKotlin bool) string {
	open := strings.IndexByte(sigLine, '(')
	if open <= 0 {
		return ""
	}
	if isKotlin {
		close := strings.LastIndexByte(sigLine, ')')
		if close > open {
			after := strings.TrimSpace(sigLine[close+1:])
			if strings.HasPrefix(after, ":") {
				ret := strings.TrimSpace(strings.TrimPrefix(after, ":"))
				if idx := strings.IndexAny(ret, " {="); idx >= 0 {
					ret = ret[:idx]
				}
				return strings.TrimSpace(ret)
			}
		}
		return ""
	}
	before := strings.TrimSpace(sigLine[:open])
	before = strings.TrimSpace(reInlineJavaAnno.ReplaceAllString(before, ""))
	toks := strings.Fields(before)
	if len(toks) < 2 {
		return ""
	}
	ret := toks[len(toks)-2]
	switch ret {
	case "public", "private", "protected", "static", "final", "abstract", "synchronized", "default", "void":
		return ""
	}
	return ret
}

func discoverExtraJVMEndpoints(f endpointSourceFile) []Endpoint {
	var endpoints []Endpoint
	lines := strings.Split(f.text, "\n")

	// 1. Spring WebFlux RouterFunctions
	if strings.Contains(f.text, "RouterFunction") || strings.Contains(f.text, "RouterFunctions") {
		for lineNum, raw := range lines {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" || strings.HasPrefix(trimmed, "//") {
				continue
			}
			for _, m := range reWebFluxRoute.FindAllStringSubmatch(trimmed, -1) {
				verb, route, handler := m[1], m[2], m[3]
				summary, desc := extractLeadingDocComment(lines, lineNum)
				endpoints = append(endpoints, Endpoint{
					Method:      verb,
					Path:        normalizeEndpointPath(route),
					Framework:   "Spring WebFlux",
					Protocol:    EndpointProtocolHTTP,
					Direction:   EndpointDirectionServer,
					Handler:     handler,
					File:        f.rel,
					Line:        lineNum,
					Summary:     summary,
					Description: desc,
					Params:      extractPathParams(route),
					SourceKind:  "code",
				})
			}
		}
	}

	// 2. Spring HTTP Interface (@HttpExchange / @GetExchange) & @FeignClient
	if strings.Contains(f.text, "Exchange") {
		classPrefix := ""
		baseURL := ""
		if fm := reSpringFeignClient.FindStringSubmatch(f.text); len(fm) > 1 {
			if um := reSpringFeignURL.FindStringSubmatch(fm[1]); len(um) > 1 {
				baseURL = um[1]
			}
		}
		typeName := ""
		for lineNum, raw := range lines {
			trimmed := strings.TrimSpace(raw)
			if m := reJavaTypeDecl.FindStringSubmatch(trimmed); len(m) > 2 {
				typeName = m[2]
			}
			if em := reSpringHttpExchange.FindStringSubmatch(trimmed); len(em) > 0 {
				anno, args := em[1], em[2]
				paths := extractSpringPaths(args)
				route := ""
				if len(paths) > 0 {
					route = paths[0]
				}
				if anno == "HttpExchange" && typeName == "" {
					classPrefix = route
					continue
				}
				verb := "GET"
				switch anno {
				case "PostExchange":
					verb = "POST"
				case "PutExchange":
					verb = "PUT"
				case "DeleteExchange":
					verb = "DELETE"
				case "PatchExchange":
					verb = "PATCH"
				case "HttpExchange":
					verb = "ANY"
				}
				handler := typeName
				var params []EndpointParam
				var body *EndpointBody
				if lineNum+1 < len(lines) {
					nextLine := strings.TrimSpace(lines[lineNum+1])
					if mm := reJavaMethodAlt.FindStringSubmatch(nextLine); len(mm) > 1 {
						if handler != "" {
							handler += "." + mm[1]
						} else {
							handler = mm[1]
						}
					}
					params, body = parseSpringMethodParamsAndBody(nextLine)
				}
				fullPath := joinEndpointPaths(classPrefix, route)
				params = mergeEndpointParams(extractPathParams(fullPath), params)
				endpoints = append(endpoints, Endpoint{
					Method:      verb,
					Path:        fullPath,
					Framework:   "Spring Client",
					Protocol:    EndpointProtocolHTTP,
					Direction:   EndpointDirectionClient,
					Handler:     handler,
					File:        f.rel,
					Line:        lineNum,
					BaseURL:     baseURL,
					Params:      params,
					RequestBody: body,
					SourceKind:  "code",
				})
			}
		}
	}

	// 3. Spring WebClient / RestClient / RestTemplate outbound calls
	if strings.Contains(f.text, "webClient") || strings.Contains(f.text, "restClient") || strings.Contains(f.text, "restTemplate") {
		for lineNum, raw := range lines {
			trimmed := strings.TrimSpace(raw)
			if strings.HasPrefix(trimmed, "//") {
				continue
			}
			for _, m := range reSpringClientCall.FindAllStringSubmatch(trimmed, -1) {
				verb, uri := strings.ToUpper(m[1]), m[2]
				endpoints = append(endpoints, Endpoint{
					Method:     verb,
					Path:       normalizeClientPath(uri),
					BaseURL:    extractClientBaseURL(uri),
					Framework:  "Spring Client",
					Protocol:   EndpointProtocolHTTP,
					Direction:  EndpointDirectionClient,
					Handler:    "WebClient." + strings.ToLower(verb),
					File:       f.rel,
					Line:       lineNum,
					Params:     extractPathParams(uri),
					SourceKind: "code",
				})
			}
			for _, m := range reSpringRestTemplate.FindAllStringSubmatch(trimmed, -1) {
				fn, uri := m[1], m[2]
				verb := "GET"
				switch {
				case strings.HasPrefix(fn, "post"):
					verb = "POST"
				case strings.HasPrefix(fn, "put"):
					verb = "PUT"
				case strings.HasPrefix(fn, "delete"):
					verb = "DELETE"
				case strings.HasPrefix(fn, "patch"):
					verb = "PATCH"
				case fn == "exchange":
					verb = "ANY"
				}
				endpoints = append(endpoints, Endpoint{
					Method:     verb,
					Path:       normalizeClientPath(uri),
					BaseURL:    extractClientBaseURL(uri),
					Framework:  "Spring Client",
					Protocol:   EndpointProtocolHTTP,
					Direction:  EndpointDirectionClient,
					Handler:    "RestTemplate." + fn,
					File:       f.rel,
					Line:       lineNum,
					Params:     extractPathParams(uri),
					SourceKind: "code",
				})
			}
		}
	}

	// 4. Spring / Jakarta WebSocket (@MessageMapping, @SubscribeMapping, @ServerEndpoint, addHandler)
	if strings.Contains(f.text, "MessageMapping") || strings.Contains(f.text, "SubscribeMapping") || strings.Contains(f.text, "ServerEndpoint") || strings.Contains(f.text, "addHandler") {
		for lineNum, raw := range lines {
			trimmed := strings.TrimSpace(raw)
			if strings.HasPrefix(trimmed, "//") {
				continue
			}
			if m := reSpringMessageMap.FindStringSubmatch(trimmed); len(m) > 2 {
				anno := m[1]
				route := extractFirstQuotedString(m[2])
				if route != "" {
					fw := "Spring WebSocket"
					if anno == "ServerEndpoint" {
						fw = "Jakarta WebSocket"
					}
					endpoints = append(endpoints, Endpoint{
						Method:     "WS",
						Path:       normalizeEndpointPath(route),
						Framework:  fw,
						Protocol:   EndpointProtocolWebSocket,
						Direction:  EndpointDirectionServer,
						Handler:    anno,
						File:       f.rel,
						Line:       lineNum,
						Params:     extractPathParams(route),
						SourceKind: "code",
					})
				}
			}
			if m := reSpringWSHandler.FindStringSubmatch(trimmed); len(m) > 1 {
				endpoints = append(endpoints, Endpoint{
					Method:     "WS",
					Path:       normalizeEndpointPath(m[1]),
					Framework:  "Spring WebSocket",
					Protocol:   EndpointProtocolWebSocket,
					Direction:  EndpointDirectionServer,
					Handler:    "WebSocketHandler",
					File:       f.rel,
					Line:       lineNum,
					SourceKind: "code",
				})
			}
		}
	}

	// 5. JAX-RS / Jakarta REST / Quarkus (@Path + @GET/@POST/...)
	if strings.Contains(f.text, "@Path") && (strings.Contains(f.text, "ws.rs") || reJAXRSMethod.MatchString(f.text)) {
		fw := "JAX-RS"
		if strings.Contains(f.text, "io.quarkus") {
			fw = "Quarkus"
		}
		classPrefix := ""
		className := ""
		var pendingMethods []string
		pendingPath := ""
		var pendingConsumes, pendingProduces []string
		deprecated := false
		for lineNum, raw := range lines {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" || strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "*") {
				continue
			}
			if strings.Contains(trimmed, "@Deprecated") {
				deprecated = true
			}
			if pm := reJAXRSPath.FindStringSubmatch(trimmed); len(pm) > 1 {
				pendingPath = pm[1]
			}
			for _, mm := range reJAXRSMethod.FindAllStringSubmatch(trimmed, -1) {
				pendingMethods = append(pendingMethods, mm[1])
			}
			if med := reJAXRSMedia.FindStringSubmatch(trimmed); len(med) > 2 {
				vals := extractAllQuotedStrings(med[2])
				if med[1] == "Consumes" {
					pendingConsumes = vals
				} else {
					pendingProduces = vals
				}
			}
			if cm := reJavaTypeDecl.FindStringSubmatch(trimmed); len(cm) > 2 {
				className = cm[2]
				classPrefix = pendingPath
				pendingPath = ""
				pendingMethods = nil
				deprecated = false
				continue
			}
			if len(pendingMethods) > 0 {
				methodName := ""
				if f.ext == ".kt" {
					if km := reKotlinFun.FindStringSubmatch(trimmed); len(km) > 1 {
						methodName = km[1]
					}
				} else if mm := reJavaMethod.FindStringSubmatch(trimmed); len(mm) > 1 {
					methodName = mm[1]
				} else if mm := reJavaMethodAlt.FindStringSubmatch(trimmed); len(mm) > 1 {
					methodName = mm[1]
				}
				if methodName != "" && !isControlKeyword(methodName) {
					fullPath := joinEndpointPaths(classPrefix, pendingPath)
					params, body := parseSpringMethodParamsAndBody(trimmed)
					params = mergeEndpointParams(extractPathParams(fullPath), params)
					summary, desc := extractLeadingDocComment(lines, lineNum)
					handler := methodName
					if className != "" {
						handler = className + "." + methodName
					}
					for _, verb := range pendingMethods {
						endpoints = append(endpoints, Endpoint{
							Method:      verb,
							Path:        fullPath,
							Framework:   fw,
							Protocol:    EndpointProtocolHTTP,
							Direction:   EndpointDirectionServer,
							Handler:     handler,
							File:        f.rel,
							Line:        lineNum,
							Summary:     summary,
							Description: desc,
							Consumes:    pendingConsumes,
							Produces:    pendingProduces,
							Params:      params,
							RequestBody: body,
							Deprecated:  deprecated,
							SourceKind:  "code",
						})
					}
					pendingMethods = nil
					pendingPath = ""
					pendingConsumes = nil
					pendingProduces = nil
					deprecated = false
				}
			}
		}
	}

	// 6. Micronaut (@Controller + @Get/@Post/...)
	if strings.Contains(f.text, "io.micronaut.http") {
		classPrefix := ""
		className := ""
		var pendingVerb, pendingPath string
		for lineNum, raw := range lines {
			trimmed := strings.TrimSpace(raw)
			if cm := reMicronautCtrl.FindStringSubmatch(trimmed); len(cm) > 0 {
				classPrefix = cm[1]
			}
			if td := reJavaTypeDecl.FindStringSubmatch(trimmed); len(td) > 2 {
				className = td[2]
				continue
			}
			if mm := reMicronautMethod.FindStringSubmatch(trimmed); len(mm) > 1 {
				pendingVerb = strings.ToUpper(mm[1])
				pendingPath = extractFirstQuotedString(mm[2])
				continue
			}
			if pendingVerb != "" {
				methodName := ""
				if f.ext == ".kt" {
					if km := reKotlinFun.FindStringSubmatch(trimmed); len(km) > 1 {
						methodName = km[1]
					}
				} else if jm := reJavaMethod.FindStringSubmatch(trimmed); len(jm) > 1 {
					methodName = jm[1]
				}
				if methodName != "" && !isControlKeyword(methodName) {
					fullPath := joinEndpointPaths(classPrefix, pendingPath)
					handler := methodName
					if className != "" {
						handler = className + "." + methodName
					}
					endpoints = append(endpoints, Endpoint{
						Method:     pendingVerb,
						Path:       fullPath,
						Framework:  "Micronaut",
						Protocol:   EndpointProtocolHTTP,
						Direction:  EndpointDirectionServer,
						Handler:    handler,
						File:       f.rel,
						Line:       lineNum,
						Params:     extractPathParams(fullPath),
						SourceKind: "code",
					})
					pendingVerb, pendingPath = "", ""
				}
			}
		}
	}

	// 7. Ktor (Kotlin routing DSL)
	if f.ext == ".kt" && (strings.Contains(f.text, "io.ktor") || strings.Contains(f.text, "routing {")) {
		type routeFrame struct {
			prefix string
			depth  int
		}
		var stack []routeFrame
		braceDepth := 0
		for lineNum, raw := range lines {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" || strings.HasPrefix(trimmed, "//") {
				continue
			}
			if rm := reKtorRouteBlock.FindStringSubmatch(trimmed); len(rm) > 1 {
				stack = append(stack, routeFrame{prefix: rm[1], depth: braceDepth + 1})
			}
			if km := reKtorMethod.FindStringSubmatch(trimmed); len(km) > 2 {
				rawVerb, routePath := strings.ToLower(km[1]), km[2]
				parts := make([]string, 0, len(stack)+1)
				for _, sf := range stack {
					parts = append(parts, sf.prefix)
				}
				parts = append(parts, routePath)
				fullPath := joinEndpointPaths(parts...)
				proto := EndpointProtocolHTTP
				verb := strings.ToUpper(rawVerb)
				if rawVerb == "websocket" {
					proto = EndpointProtocolWebSocket
					verb = "WS"
				}
				endpoints = append(endpoints, Endpoint{
					Method:     verb,
					Path:       fullPath,
					Framework:  "Ktor",
					Protocol:   proto,
					Direction:  EndpointDirectionServer,
					Handler:    "routing." + rawVerb,
					File:       f.rel,
					Line:       lineNum,
					Params:     extractPathParams(fullPath),
					SourceKind: "code",
				})
			}
			braceDepth += countBracesOutsideStrings(trimmed)
			for len(stack) > 0 && braceDepth < stack[len(stack)-1].depth {
				stack = stack[:len(stack)-1]
			}
		}
	}

	return endpoints
}

// --- Extra JS / TS Frameworks: NestJS, Next.js App Router, WebSocket, fetch/axios clients ---

var (
	reNestController = regexp.MustCompile(`@Controller\s*\(\s*(?:['"]([^'"]*)['"])?\s*\)`)
	reNestMethod     = regexp.MustCompile(`@(Get|Post|Put|Delete|Patch|Head|Options|All)\s*\(\s*(?:['"]([^'"]*)['"])?\s*\)`)
	reNestClass      = regexp.MustCompile(`\bclass\s+([A-Za-z_$][A-Za-z0-9_$]*)`)
	reNestHandler    = regexp.MustCompile(`^\s*(?:public\s+|private\s+|protected\s+)?(?:async\s+)?([A-Za-z_$][A-Za-z0-9_$]*)\s*\(`)
	reNestBodyParam  = regexp.MustCompile(`@Body\s*\([^)]*\)\s+[A-Za-z_$][A-Za-z0-9_$]*\s*:\s*([A-Za-z_$][A-Za-z0-9_$<>]*)`)
	reNestQueryParam = regexp.MustCompile(`@Query\s*\(\s*(?:['"]([^'"]*)['"])?\s*\)\s+([A-Za-z_$][A-Za-z0-9_$]*)(?:\s*:\s*([A-Za-z_$][A-Za-z0-9_$]*))?`)
	reNextExportVerb = regexp.MustCompile(`export\s+(?:async\s+)?(?:function|const)\s+(GET|POST|PUT|DELETE|PATCH|HEAD|OPTIONS)\b`)
	reJSFetchCall    = regexp.MustCompile(`\bfetch\s*\(\s*['"` + "`" + `]([^'"` + "`" + `]+)['"` + "`" + `](?:\s*,\s*\{[^}]*method\s*:\s*['"]([A-Za-z]+)['"])?`)
	reJSAxiosCall    = regexp.MustCompile(`\baxios\.(get|post|put|delete|patch|head|options)\s*(?:<[^>]+>)?\s*\(\s*['"` + "`" + `]([^'"` + "`" + `]+)['"` + "`" + `]`)
	reJSWSServer     = regexp.MustCompile(`new\s+(?:WebSocketServer|ws\.Server)\s*\(\s*\{[^}]*path\s*:\s*['"]([^'"]+)['"]`)
)

func discoverExtraJSEndpoints(f endpointSourceFile) []Endpoint {
	var endpoints []Endpoint
	lines := strings.Split(f.text, "\n")

	// 1. NestJS (@Controller + @Get/@Post/...)
	if strings.Contains(f.text, "@nestjs/") || strings.Contains(f.text, "@Controller") {
		classPrefix := ""
		className := ""
		pendingVerb, pendingPath := "", ""
		for lineNum, raw := range lines {
			trimmed := strings.TrimSpace(raw)
			if cm := reNestController.FindStringSubmatch(trimmed); len(cm) > 0 {
				classPrefix = cm[1]
			}
			if cl := reNestClass.FindStringSubmatch(trimmed); len(cl) > 1 {
				className = cl[1]
				continue
			}
			if mm := reNestMethod.FindStringSubmatch(trimmed); len(mm) > 1 {
				pendingVerb = strings.ToUpper(mm[1])
				if pendingVerb == "ALL" {
					pendingVerb = "ANY"
				}
				pendingPath = mm[2]
				continue
			}
			if pendingVerb != "" && !strings.HasPrefix(trimmed, "@") {
				if hm := reNestHandler.FindStringSubmatch(trimmed); len(hm) > 1 {
					fn := hm[1]
					sig := trimmed
					for k := lineNum + 1; k < len(lines) && k <= lineNum+12 && !hasBalancedSignatureParens(sig); k++ {
						sig += " " + strings.TrimSpace(lines[k])
					}
					argList := extractBalancedParensContent(sig)
					fullPath := joinEndpointPaths(classPrefix, pendingPath)
					params := extractPathParams(fullPath)
					for _, qm := range reNestQueryParam.FindAllStringSubmatch(argList, -1) {
						qname := qm[1]
						if qname == "" {
							qname = qm[2]
						}
						qtype := qm[3]
						if qtype == "" {
							qtype = "string"
						}
						params = append(params, EndpointParam{Name: qname, In: "query", Type: qtype})
					}
					var body *EndpointBody
					if bm := reNestBodyParam.FindStringSubmatch(argList); len(bm) > 1 {
						body = &EndpointBody{ContentType: "application/json", TypeName: bm[1]}
					}
					summary, desc := extractLeadingDocComment(lines, lineNum)
					handler := fn
					if className != "" {
						handler = className + "." + fn
					}
					endpoints = append(endpoints, Endpoint{
						Method:      pendingVerb,
						Path:        fullPath,
						Framework:   "NestJS",
						Protocol:    EndpointProtocolHTTP,
						Direction:   EndpointDirectionServer,
						Handler:     handler,
						File:        f.rel,
						Line:        lineNum,
						Summary:     summary,
						Description: desc,
						Params:      params,
						RequestBody: body,
						SourceKind:  "code",
					})
					pendingVerb, pendingPath = "", ""
				}
			}
		}
	}

	// 2. Next.js App Router (app/api/.../route.{ts,js})
	if routePath, ok := nextJSAppRouterPath(f.rel); ok {
		for lineNum, raw := range lines {
			if m := reNextExportVerb.FindStringSubmatch(raw); len(m) > 1 {
				verb := m[1]
				summary, desc := extractLeadingDocComment(lines, lineNum)
				endpoints = append(endpoints, Endpoint{
					Method:      verb,
					Path:        routePath,
					Framework:   "Next.js",
					Protocol:    EndpointProtocolHTTP,
					Direction:   EndpointDirectionServer,
					Handler:     "route." + verb,
					File:        f.rel,
					Line:        lineNum,
					Summary:     summary,
					Description: desc,
					Params:      extractPathParams(routePath),
					SourceKind:  "code",
				})
			}
		}
	}

	// 3. JS/TS WebSocket Server
	if strings.Contains(f.text, "WebSocketServer") || strings.Contains(f.text, "ws.Server") {
		for lineNum, raw := range lines {
			if m := reJSWSServer.FindStringSubmatch(raw); len(m) > 1 {
				endpoints = append(endpoints, Endpoint{
					Method:     "WS",
					Path:       normalizeEndpointPath(m[1]),
					Framework:  "WebSocket",
					Protocol:   EndpointProtocolWebSocket,
					Direction:  EndpointDirectionServer,
					Handler:    "WebSocketServer",
					File:       f.rel,
					Line:       lineNum,
					SourceKind: "code",
				})
			}
		}
	}

	// 4. JS/TS Outbound Client calls (fetch / axios)
	if strings.Contains(f.text, "fetch(") || strings.Contains(f.text, "axios.") {
		for lineNum, raw := range lines {
			trimmed := strings.TrimSpace(raw)
			if strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "*") {
				continue
			}
			for _, m := range reJSFetchCall.FindAllStringSubmatch(trimmed, -1) {
				target := m[1]
				if !isLikelyEndpointURL(target) {
					continue
				}
				verb := "GET"
				if m[2] != "" {
					verb = strings.ToUpper(m[2])
				}
				endpoints = append(endpoints, Endpoint{
					Method:     verb,
					Path:       normalizeClientPath(target),
					BaseURL:    extractClientBaseURL(target),
					Framework:  "HTTP Client",
					Protocol:   EndpointProtocolHTTP,
					Direction:  EndpointDirectionClient,
					Handler:    "fetch",
					File:       f.rel,
					Line:       lineNum,
					Params:     extractPathParams(target),
					SourceKind: "code",
				})
			}
			for _, m := range reJSAxiosCall.FindAllStringSubmatch(trimmed, -1) {
				verb, target := strings.ToUpper(m[1]), m[2]
				if !isLikelyEndpointURL(target) {
					continue
				}
				endpoints = append(endpoints, Endpoint{
					Method:     verb,
					Path:       normalizeClientPath(target),
					BaseURL:    extractClientBaseURL(target),
					Framework:  "HTTP Client",
					Protocol:   EndpointProtocolHTTP,
					Direction:  EndpointDirectionClient,
					Handler:    "axios." + strings.ToLower(verb),
					File:       f.rel,
					Line:       lineNum,
					Params:     extractPathParams(target),
					SourceKind: "code",
				})
			}
		}
	}

	return endpoints
}

func nextJSAppRouterPath(slashRel string) (string, bool) {
	base := path.Base(slashRel)
	switch base {
	case "route.ts", "route.js", "route.mts", "route.mjs":
	default:
		return "", false
	}
	dir := path.Dir(slashRel)
	parts := strings.Split(strings.Trim(dir, "/"), "/")
	apiStart := -1
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == "app" && parts[i+1] == "api" {
			apiStart = i + 1
			break
		}
	}
	if apiStart < 0 {
		return "", false
	}
	var out []string
	for _, seg := range parts[apiStart:] {
		if seg == "" || (strings.HasPrefix(seg, "(") && strings.HasSuffix(seg, ")")) {
			continue
		}
		if m := reNextDynamicSeg.FindStringSubmatch(seg); len(m) > 0 {
			name := m[1]
			if name == "" {
				name = m[2]
			}
			out = append(out, "{"+name+"}")
		} else {
			out = append(out, seg)
		}
	}
	return "/" + strings.Join(out, "/"), true
}

func isLikelyEndpointURL(s string) bool {
	return strings.HasPrefix(s, "/") || strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://")
}

func extractClientBaseURL(raw string) string {
	if strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") {
		schemeEnd := strings.Index(raw, "://") + 3
		rest := raw[schemeEnd:]
		if slash := strings.IndexByte(rest, '/'); slash >= 0 {
			return raw[:schemeEnd+slash]
		}
		return raw
	}
	return ""
}

func normalizeClientPath(raw string) string {
	s := raw
	if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
		schemeEnd := strings.Index(s, "://") + 3
		rest := s[schemeEnd:]
		if slash := strings.IndexByte(rest, '/'); slash >= 0 {
			s = rest[slash:]
		} else {
			s = "/"
		}
	}
	if q := strings.IndexByte(s, '?'); q >= 0 {
		s = s[:q]
	}
	return normalizeEndpointPath(s)
}

// --- Extra Python Frameworks: Django / DRF & FastAPI WebSocket ---

var (
	rePyWSRoute    = regexp.MustCompile(`^\s*@([A-Za-z_][A-Za-z0-9_]*)\.websocket\s*\(\s*["']([^"']+)["']`)
	reDjangoPath   = regexp.MustCompile(`\b(?:re_path|path)\s*\(\s*r?["']([^"']*)["']\s*,\s*([A-Za-z_][A-Za-z0-9_.]*(?:\.as_view\(\))?)`)
	reDRFRegister  = regexp.MustCompile(`\b[A-Za-z_][A-Za-z0-9_]*\.register\s*\(\s*r?["']([^"']+)["']\s*,\s*([A-Za-z_][A-Za-z0-9_.]*)`)
	reDRFAPIView   = regexp.MustCompile(`^\s*@api_view\s*\(\s*\[([^\]]+)\]\s*\)`)
	rePyDefFull    = regexp.MustCompile(`^\s*(?:async\s+)?def\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(([^)]*)\)`)
	rePyParamTyped = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)\s*(?::\s*([^=]+))?(?:=\s*(.+))?$`)
)

func parseFastAPIWebSocketRoutes(f endpointSourceFile) []pythonPendingExport {
	if !strings.Contains(f.text, ".websocket(") {
		return nil
	}
	lines := strings.Split(f.text, "\n")
	localPrefixes := make(map[string]string)
	for _, m := range rePyRouterDecl.FindAllStringSubmatch(f.text, -1) {
		if pm := rePyPrefixArg.FindStringSubmatch(m[3]); len(pm) > 1 {
			localPrefixes[m[1]] = pm[1]
		}
	}
	var out []pythonPendingExport
	for lineNum, raw := range lines {
		if m := rePyWSRoute.FindStringSubmatch(raw); len(m) > 2 {
			recv, route := m[1], m[2]
			handler := "websocket"
			if lineNum+1 < len(lines) {
				if dm := rePyDef.FindStringSubmatch(lines[lineNum+1]); len(dm) > 1 {
					handler = dm[1]
				}
			}
			out = append(out, pythonPendingExport{
				receiver:    recv,
				localPrefix: localPrefixes[recv],
				rawPath:     route,
				ep: Endpoint{
					Method:     "WS",
					Path:       route,
					Framework:  "FastAPI",
					Protocol:   EndpointProtocolWebSocket,
					Direction:  EndpointDirectionServer,
					Handler:    handler,
					File:       f.rel,
					Line:       lineNum,
					Params:     extractPathParams(route),
					SourceKind: "code",
				},
			})
		}
	}
	return out
}

func discoverExtraPythonEndpoints(f endpointSourceFile) []Endpoint {
	var endpoints []Endpoint
	lines := strings.Split(f.text, "\n")

	// Django urls.py & DRF routers
	if strings.Contains(f.text, "django") || strings.Contains(f.text, "urlpatterns") || strings.Contains(f.text, "rest_framework") {
		for lineNum, raw := range lines {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
			if dm := reDjangoPath.FindStringSubmatch(trimmed); len(dm) > 2 {
				route, view := dm[1], dm[2]
				if strings.HasPrefix(view, "include") {
					continue
				}
				cleanRoute := normalizeEndpointPath(strings.TrimLeft(route, "^"))
				cleanRoute = strings.TrimRight(cleanRoute, "$")
				endpoints = append(endpoints, Endpoint{
					Method:     "ANY",
					Path:       cleanRoute,
					Framework:  "Django",
					Protocol:   EndpointProtocolHTTP,
					Direction:  EndpointDirectionServer,
					Handler:    view,
					File:       f.rel,
					Line:       lineNum,
					Params:     extractPathParams(cleanRoute),
					SourceKind: "code",
				})
			}
			if rm := reDRFRegister.FindStringSubmatch(trimmed); len(rm) > 2 {
				prefix, viewSet := rm[1], rm[2]
				basePath := normalizeEndpointPath(prefix)
				itemPath := joinEndpointPaths(basePath, "{id}")
				for _, spec := range []struct{ verb, p, action string }{
					{"GET", basePath, "list"},
					{"POST", basePath, "create"},
					{"GET", itemPath, "retrieve"},
					{"PUT", itemPath, "update"},
					{"DELETE", itemPath, "destroy"},
				} {
					endpoints = append(endpoints, Endpoint{
						Method:     spec.verb,
						Path:       spec.p,
						Framework:  "Django REST",
						Protocol:   EndpointProtocolHTTP,
						Direction:  EndpointDirectionServer,
						Handler:    viewSet + "." + spec.action,
						File:       f.rel,
						Line:       lineNum,
						Params:     extractPathParams(spec.p),
						SourceKind: "code",
					})
				}
			}
			if am := reDRFAPIView.FindStringSubmatch(raw); len(am) > 1 {
				verbs := extractAllQuotedStrings(am[1])
				if lineNum+1 < len(lines) {
					if dm := rePyDef.FindStringSubmatch(lines[lineNum+1]); len(dm) > 1 {
						summary, desc := extractPythonDocstring(lines, lineNum+1)
						for _, v := range verbs {
							endpoints = append(endpoints, Endpoint{
								Method:      strings.ToUpper(v),
								Path:        "/" + dm[1],
								Framework:   "Django REST",
								Protocol:    EndpointProtocolHTTP,
								Direction:   EndpointDirectionServer,
								Handler:     dm[1],
								File:        f.rel,
								Line:        lineNum + 1,
								Summary:     summary,
								Description: desc,
								SourceKind:  "code",
							})
						}
					}
				}
			}
		}
	}

	return endpoints
}

func parsePythonHandlerParams(rawLine string, pathParams []EndpointParam, dtos map[string][]EndpointField) ([]EndpointParam, *EndpointBody, string) {
	dm := rePyDefFull.FindStringSubmatch(rawLine)
	if len(dm) < 3 {
		return pathParams, nil, ""
	}
	pathSet := make(map[string]int, len(pathParams))
	out := make([]EndpointParam, len(pathParams))
	copy(out, pathParams)
	for i, p := range out {
		pathSet[p.Name] = i
	}
	var body *EndpointBody
	var candidateBodyType string
	for _, seg := range splitEndpointTopLevelCommas(dm[2]) {
		seg = strings.TrimSpace(seg)
		if seg == "" || seg == "self" || seg == "cls" || seg == "request" || seg == "req" {
			continue
		}
		pm := rePyParamTyped.FindStringSubmatch(seg)
		if len(pm) == 0 {
			continue
		}
		name, typ, defVal := pm[1], strings.TrimSpace(pm[2]), strings.TrimSpace(pm[3])
		if strings.Contains(defVal, "Depends(") || strings.Contains(typ, "Request") || strings.Contains(typ, "Response") {
			continue
		}
		if idx, isPath := pathSet[name]; isPath {
			if typ != "" {
				out[idx].Type = typ
			}
			continue
		}
		if typ != "" && dtos != nil {
			if fields, ok := dtos[typ]; ok {
				body = &EndpointBody{
					ContentType: "application/json",
					TypeName:    typ,
					Fields:      fields,
					SampleJSON:  synthesizeSampleJSON(fields, 0),
				}
				continue
			}
		}
		// Candidate cross-file Pydantic/DTO model type (PascalCase non-primitive identifier).
		if body == nil && candidateBodyType == "" && isLikelyPythonModelType(typ) {
			candidateBodyType = typ
			continue
		}
		if typ != "" || defVal != "" {
			if typ == "" {
				typ = "string"
			}
			out = append(out, EndpointParam{
				Name:     name,
				In:       "query",
				Type:     typ,
				Required: defVal == "",
				Default:  strings.Trim(defVal, `"'`),
			})
		}
	}
	return out, body, candidateBodyType
}

func isLikelyPythonModelType(typ string) bool {
	typ = strings.TrimSpace(typ)
	if len(typ) < 2 || typ[0] < 'A' || typ[0] > 'Z' {
		return false
	}
	if strings.ContainsAny(typ, "[]()|, ") {
		return false
	}
	switch typ {
	case "Any", "Optional", "Union", "List", "Dict", "Set", "Tuple", "UUID", "Decimal", "Date", "Datetime", "BackgroundTasks", "UploadFile", "WebSocket":
		return false
	}
	return true
}

// --- Extra Go Frameworks: Fiber, Gorilla Mux, WebSocket ---

var (
	reGoMuxHandle  = regexp.MustCompile(`\b([A-Za-z_][A-Za-z0-9_]*)\.HandleFunc\s*\(\s*"([^"]+)"\s*,\s*([^,)]+)\)(?:\.Methods\s*\(([^)]+)\))?`)
	reGoMuxPrefix  = regexp.MustCompile(`\b([A-Za-z_][A-Za-z0-9_]*)\s*:?=\s*([A-Za-z_][A-Za-z0-9_]*)\.PathPrefix\s*\(\s*"([^"]+)"\s*\)\.Subrouter`)
	reGoWSUpgrade  = regexp.MustCompile(`\b(?:upgrader\.Upgrade|websocket\.Accept)\s*\(`)
	reGoDecodeType = regexp.MustCompile(`\bvar\s+([A-Za-z_][A-Za-z0-9_]*)\s+([A-Za-z_][A-Za-z0-9_.]*)`)
)

func detectGoPortHint(text string) string {
	if m := reCodePortHint.FindStringSubmatch(text); len(m) > 0 {
		for _, g := range m[1:] {
			if g != "" {
				return g
			}
		}
	}
	return ""
}

// --- PHP Laravel Resource Expansion ---

var reLaravelResource = regexp.MustCompile(`Route::(apiResource|resource)\s*\(\s*['"]([^'"]+)['"]\s*,\s*([^,)]+)`)

func expandLaravelResource(kind, resource, rawHandler, prefix, file string, lineNum int) []Endpoint {
	base := joinEndpointPaths(prefix, resource)
	singular := strings.TrimSuffix(path.Base(strings.Trim(resource, "/")), "s")
	if singular == "" {
		singular = "id"
	}
	item := joinEndpointPaths(base, "{"+singular+"}")
	ctrl := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rawHandler), "::class"))
	routes := []struct{ verb, p, action string }{
		{"GET", base, "index"},
		{"POST", base, "store"},
		{"GET", item, "show"},
		{"PUT", item, "update"},
		{"DELETE", item, "destroy"},
	}
	if kind == "resource" {
		routes = append(routes,
			struct{ verb, p, action string }{"GET", joinEndpointPaths(base, "create"), "create"},
			struct{ verb, p, action string }{"GET", joinEndpointPaths(item, "edit"), "edit"},
		)
	}
	out := make([]Endpoint, 0, len(routes))
	for _, r := range routes {
		out = append(out, Endpoint{
			Method:     r.verb,
			Path:       r.p,
			Framework:  "Laravel",
			Protocol:   EndpointProtocolHTTP,
			Direction:  EndpointDirectionServer,
			Handler:    ctrl + "::" + r.action,
			File:       file,
			Line:       lineNum,
			Params:     extractPathParams(r.p),
			SourceKind: "code",
		})
	}
	return out
}
