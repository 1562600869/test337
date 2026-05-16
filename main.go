package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
)

type Contract struct {
	Version   string     `json:"version"`
	Name      string     `json:"name"`
	Endpoints []Endpoint `json:"endpoints"`
}

type Endpoint struct {
	Name     string              `json:"name"`
	Request  RequestDefinition   `json:"request"`
	Response []ResponseWithCondition `json:"response"`
}

type RequestDefinition struct {
	Method  string                 `json:"method"`
	Path    string                 `json:"path"`
	Headers map[string]string      `json:"headers"`
	Body    map[string]interface{} `json:"body"`
}

type ResponseWithCondition struct {
	Condition *Condition         `json:"condition,omitempty"`
	Response  ResponseDefinition `json:"response"`
}

type Condition struct {
	QueryParam string `json:"queryParam,omitempty"`
	Header     string `json:"header,omitempty"`
	Method     string `json:"method,omitempty"`
}

type ResponseDefinition struct {
	Status   int                    `json:"status"`
	Headers  map[string]string      `json:"headers"`
	Body     map[string]SchemaField `json:"body"`
	Examples map[string]interface{} `json:"examples"`
}

type SchemaField struct {
	Type     string                    `json:"type"`
	Required bool                      `json:"required,omitempty"`
	Properties map[string]SchemaField `json:"properties,omitempty"`
	Items    *SchemaField              `json:"items,omitempty"`
}

type CheckResult struct {
	Endpoint string
	Passed   bool
	Details  []string
}

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	switch os.Args[1] {
	case "verify":
		handleVerify()
	case "mock":
		handleMock()
	case "diff":
		handleDiff()
	default:
		fmt.Printf("Unknown command: %s\n", os.Args[1])
		printUsage()
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Println("Usage:")
	fmt.Println("  go run main.go verify --contract <api.json> --provider <http://localhost:8080>")
	fmt.Println("  go run main.go mock --contract <api.json> --port <8888>")
	fmt.Println("  go run main.go diff --old <old.json> --new <new.json>")
}

func handleVerify() {
	fs := flag.NewFlagSet("verify", flag.ExitOnError)
	contractPath := fs.String("contract", "", "Path to contract JSON file")
	providerURL := fs.String("provider", "", "Provider base URL")
	fs.Parse(os.Args[2:])

	if *contractPath == "" || *providerURL == "" {
		fmt.Println("Error: --contract and --provider are required")
		fs.PrintDefaults()
		os.Exit(1)
	}

	contract, err := loadContract(*contractPath)
	if err != nil {
		fmt.Printf("Error loading contract: %v\n", err)
		os.Exit(1)
	}

	results := verifyProvider(contract, *providerURL)
	passed, score := printReport(results)

	if !passed {
		os.Exit(1)
	}
	fmt.Printf("\nCompatibility Score: %.1f%%\n", score)
}

func handleMock() {
	fs := flag.NewFlagSet("mock", flag.ExitOnError)
	contractPath := fs.String("contract", "", "Path to contract JSON file")
	port := fs.String("port", "8888", "Port to run mock server")
	fs.Parse(os.Args[2:])

	if *contractPath == "" {
		fmt.Println("Error: --contract is required")
		fs.PrintDefaults()
		os.Exit(1)
	}

	contract, err := loadContract(*contractPath)
	if err != nil {
		fmt.Printf("Error loading contract: %v\n", err)
		os.Exit(1)
	}

	startMockServer(contract, *port)
}

func handleDiff() {
	fs := flag.NewFlagSet("diff", flag.ExitOnError)
	oldPath := fs.String("old", "", "Path to old contract JSON file")
	newPath := fs.String("new", "", "Path to new contract JSON file")
	fs.Parse(os.Args[2:])

	if *oldPath == "" || *newPath == "" {
		fmt.Println("Error: --old and --new are required")
		fs.PrintDefaults()
		os.Exit(1)
	}

	oldContract, err := loadContract(*oldPath)
	if err != nil {
		fmt.Printf("Error loading old contract: %v\n", err)
		os.Exit(1)
	}

	newContract, err := loadContract(*newPath)
	if err != nil {
		fmt.Printf("Error loading new contract: %v\n", err)
		os.Exit(1)
	}

	hasBreakingChanges := compareContracts(oldContract, newContract)
	if hasBreakingChanges {
		os.Exit(1)
	}
}

func loadContract(path string) (*Contract, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var contract Contract
	if err := json.Unmarshal(data, &contract); err != nil {
		return nil, err
	}

	return &contract, nil
}

func getDefaultResponse(endpoint Endpoint) *ResponseDefinition {
	for _, rc := range endpoint.Response {
		if rc.Condition == nil {
			return &rc.Response
		}
	}
	if len(endpoint.Response) > 0 {
		return &endpoint.Response[0].Response
	}
	return nil
}

func verifyProvider(contract *Contract, providerURL string) []CheckResult {
	var results []CheckResult

	for _, endpoint := range contract.Endpoints {
		result := CheckResult{
			Endpoint: endpoint.Name,
			Passed:   true,
		}

		url := strings.TrimSuffix(providerURL, "/") + endpoint.Request.Path
		
		reqBody := ""
		if endpoint.Request.Body != nil {
			bodyBytes, _ := json.Marshal(endpoint.Request.Body)
			reqBody = string(bodyBytes)
		}

		req, err := http.NewRequest(endpoint.Request.Method, url, strings.NewReader(reqBody))
		if err != nil {
			result.Passed = false
			result.Details = append(result.Details, fmt.Sprintf("Failed to create request: %v", err))
			results = append(results, result)
			continue
		}

		for k, v := range endpoint.Request.Headers {
			req.Header.Set(k, v)
		}
		req.Header.Set("Content-Type", "application/json")

		client := &http.Client{}
		resp, err := client.Do(req)
		if err != nil {
			result.Passed = false
			result.Details = append(result.Details, fmt.Sprintf("Request failed: %v", err))
			results = append(results, result)
			continue
		}
		defer resp.Body.Close()

		defaultResp := getDefaultResponse(endpoint)
		if defaultResp == nil {
			result.Passed = false
			result.Details = append(result.Details, "No default response defined in contract")
			results = append(results, result)
			continue
		}

		if resp.StatusCode != defaultResp.Status {
			result.Passed = false
			result.Details = append(result.Details, 
				fmt.Sprintf("Status code mismatch: expected %d, got %d", defaultResp.Status, resp.StatusCode))
		}

		for k := range defaultResp.Headers {
			if resp.Header.Get(k) == "" {
				result.Passed = false
				result.Details = append(result.Details, 
					fmt.Sprintf("Missing required header: %s", k))
			}
		}

		bodyBytes, _ := io.ReadAll(resp.Body)
		if len(bodyBytes) > 0 && len(defaultResp.Body) > 0 {
			var respBody interface{}
			if err := json.Unmarshal(bodyBytes, &respBody); err != nil {
				result.Details = append(result.Details, fmt.Sprintf("Warning: could not parse response body: %v", err))
			} else {
				issues := validateSchema(defaultResp.Body, respBody, "")
				if len(issues) > 0 {
					result.Passed = false
					result.Details = append(result.Details, issues...)
				}
			}
		}

		results = append(results, result)
	}

	return results
}

func validateSchema(schema map[string]SchemaField, actual interface{}, path string) []string {
	var issues []string
	
	actualMap, ok := actual.(map[string]interface{})
	if !ok {
		if path == "" {
			path = "root"
		}
		issues = append(issues, fmt.Sprintf("Expected object at '%s', got %T", path, actual))
		return issues
	}

	for key, fieldSchema := range schema {
		fullPath := key
		if path != "" {
			fullPath = path + "." + key
		}

		value, exists := actualMap[key]
		
		if fieldSchema.Required && !exists {
			issues = append(issues, fmt.Sprintf("Missing required field: %s", fullPath))
			continue
		}

		if !exists {
			continue
		}

		actualType := getType(value)
		if !typeMatches(fieldSchema.Type, actualType) {
			issues = append(issues,
				fmt.Sprintf("Type mismatch for '%s': expected %s, got %s", fullPath, fieldSchema.Type, actualType))
			continue
		}

		if fieldSchema.Type == "object" && fieldSchema.Properties != nil {
			nestedIssues := validateSchema(fieldSchema.Properties, value, fullPath)
			issues = append(issues, nestedIssues...)
		}

		if fieldSchema.Type == "array" && fieldSchema.Items != nil {
			arrayValue, ok := value.([]interface{})
			if ok {
				for idx, item := range arrayValue {
					itemPath := fmt.Sprintf("%s[%d]", fullPath, idx)
					if fieldSchema.Items.Type == "object" && fieldSchema.Items.Properties != nil {
						nestedIssues := validateSchema(fieldSchema.Items.Properties, item, itemPath)
						issues = append(issues, nestedIssues...)
					} else {
						itemType := getType(item)
						if !typeMatches(fieldSchema.Items.Type, itemType) {
							issues = append(issues,
								fmt.Sprintf("Type mismatch for '%s': expected %s, got %s", itemPath, fieldSchema.Items.Type, itemType))
						}
					}
				}
			}
		}
	}

	return issues
}

func getType(v interface{}) string {
	switch v.(type) {
	case string:
		return "string"
	case float64, json.Number:
		return "number"
	case bool:
		return "boolean"
	case []interface{}:
		return "array"
	case map[string]interface{}:
		return "object"
	case nil:
		return "null"
	default:
		return "unknown"
	}
}

func typeMatches(expected, actual string) bool {
	if expected == actual {
		return true
	}
	if expected == "number" && actual == "number" {
		return true
	}
	if expected == "number" && (actual == "int" || actual == "float") {
		return true
	}
	return false
}

func printReport(results []CheckResult) (bool, float64) {
	passedCount := 0
	totalCount := len(results)

	fmt.Println("\n=== Contract Verification Report ===")
	for _, result := range results {
		status := "PASS"
		if !result.Passed {
			status = "FAIL"
		}
		fmt.Printf("\n[%s] Endpoint: %s\n", status, result.Endpoint)
		for _, detail := range result.Details {
			fmt.Printf("  - %s\n", detail)
		}
		if result.Passed {
			passedCount++
		}
	}

	score := float64(passedCount) / float64(totalCount) * 100
	allPassed := passedCount == totalCount

	return allPassed, score
}

func matchesCondition(cond *Condition, r *http.Request) bool {
	if cond == nil {
		return true
	}

	if cond.QueryParam != "" {
		parts := strings.SplitN(cond.QueryParam, "=", 2)
		if len(parts) == 2 {
			key, expectedValue := parts[0], parts[1]
			actualValue := r.URL.Query().Get(key)
			if actualValue != expectedValue {
				return false
			}
		}
	}

	if cond.Header != "" {
		parts := strings.SplitN(cond.Header, "=", 2)
		if len(parts) == 2 {
			key, expectedValue := parts[0], parts[1]
			actualValue := r.Header.Get(key)
			if actualValue != expectedValue {
				return false
			}
		}
	}

	if cond.Method != "" && cond.Method != r.Method {
		return false
	}

	return true
}

func findMatchingResponse(endpoint Endpoint, r *http.Request) *ResponseDefinition {
	for _, rc := range endpoint.Response {
		if matchesCondition(rc.Condition, r) {
			return &rc.Response
		}
	}
	return getDefaultResponse(endpoint)
}

func startMockServer(contract *Contract, port string) {
	for _, endpoint := range contract.Endpoints {
		e := endpoint
		http.HandleFunc(endpoint.Request.Path, func(w http.ResponseWriter, r *http.Request) {
			resp := findMatchingResponse(e, r)
			if resp == nil {
				http.Error(w, "No matching response found", http.StatusInternalServerError)
				return
			}

			for k, v := range resp.Headers {
				w.Header().Set(k, v)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(resp.Status)

			responseBody := resp.Examples
			if responseBody == nil {
				responseBody = generateExampleFromSchema(resp.Body)
			}

			json.NewEncoder(w).Encode(responseBody)
		})
		fmt.Printf("Mapped: %s %s (%d conditional responses)\n", e.Request.Method, e.Request.Path, len(e.Response))
	}

	fmt.Printf("\nMock server running on http://localhost:%s\n", port)
	http.ListenAndServe(":"+port, nil)
}

func generateExampleFromSchema(schema map[string]SchemaField) map[string]interface{} {
	example := make(map[string]interface{})
	
	for key, field := range schema {
		switch field.Type {
		case "string":
			example[key] = "example_string"
		case "number":
			example[key] = 42
		case "boolean":
			example[key] = true
		case "array":
			if field.Items != nil && field.Items.Type == "object" {
				example[key] = []interface{}{generateExampleFromSchema(field.Items.Properties)}
			} else {
				example[key] = []interface{}{}
			}
		case "object":
			if field.Properties != nil {
				example[key] = generateExampleFromSchema(field.Properties)
			} else {
				example[key] = map[string]interface{}{}
			}
		default:
			example[key] = nil
		}
	}

	return example
}

func compareContracts(old, new *Contract) bool {
	fmt.Println("\n=== Contract Diff Report ===")
	fmt.Printf("Old version: %s\n", old.Version)
	fmt.Printf("New version: %s\n", new.Version)

	hasBreakingChanges := false
	breakingChanges := []string{}
	nonBreakingChanges := []string{}

	oldEndpoints := make(map[string]Endpoint)
	for _, e := range old.Endpoints {
		oldEndpoints[e.Name] = e
	}

	newEndpoints := make(map[string]Endpoint)
	for _, e := range new.Endpoints {
		newEndpoints[e.Name] = e
	}

	for name, oldEp := range oldEndpoints {
		newEp, exists := newEndpoints[name]
		if !exists {
			hasBreakingChanges = true
			breakingChanges = append(breakingChanges, 
				fmt.Sprintf("Endpoint removed: %s (%s %s)", name, oldEp.Request.Method, oldEp.Request.Path))
			continue
		}

		oldDefault := getDefaultResponse(oldEp)
		newDefault := getDefaultResponse(newEp)
		
		if oldDefault != nil && newDefault != nil {
			if oldDefault.Status != newDefault.Status {
				hasBreakingChanges = true
				breakingChanges = append(breakingChanges,
					fmt.Sprintf("Endpoint '%s': status code changed from %d to %d", 
						name, oldDefault.Status, newDefault.Status))
			}

			fieldChanges := compareFields(oldDefault.Body, newDefault.Body, name)
			for _, fc := range fieldChanges {
				if fc.isBreaking {
					hasBreakingChanges = true
					breakingChanges = append(breakingChanges, fc.message)
				} else {
					nonBreakingChanges = append(nonBreakingChanges, fc.message)
				}
			}
		}
	}

	for name := range newEndpoints {
		if _, exists := oldEndpoints[name]; !exists {
			nonBreakingChanges = append(nonBreakingChanges,
				fmt.Sprintf("New endpoint added: %s", name))
		}
	}

	fmt.Println("\n--- Breaking Changes ---")
	if len(breakingChanges) == 0 {
		fmt.Println("  None")
	} else {
		for _, c := range breakingChanges {
			fmt.Printf("  - %s\n", c)
		}
	}

	fmt.Println("\n--- Non-Breaking Changes ---")
	if len(nonBreakingChanges) == 0 {
		fmt.Println("  None")
	} else {
		for _, c := range nonBreakingChanges {
			fmt.Printf("  - %s\n", c)
		}
	}

	return hasBreakingChanges
}

type FieldChange struct {
	message    string
	isBreaking bool
}

func compareFields(oldSchema, newSchema map[string]SchemaField, endpointName string) []FieldChange {
	var changes []FieldChange

	for fieldName, oldField := range oldSchema {
		newField, exists := newSchema[fieldName]
		if !exists {
			if oldField.Required {
				changes = append(changes, FieldChange{
					message:    fmt.Sprintf("Endpoint '%s': required field '%s' removed", endpointName, fieldName),
					isBreaking: true,
				})
			} else {
				changes = append(changes, FieldChange{
					message:    fmt.Sprintf("Endpoint '%s': optional field '%s' removed", endpointName, fieldName),
					isBreaking: true,
				})
			}
			continue
		}

		if oldField.Type != newField.Type {
			changes = append(changes, FieldChange{
				message:    fmt.Sprintf("Endpoint '%s': field '%s' type changed from %s to %s", endpointName, fieldName, oldField.Type, newField.Type),
				isBreaking: true,
			})
		}

		if oldField.Required && !newField.Required {
			changes = append(changes, FieldChange{
				message:    fmt.Sprintf("Endpoint '%s': field '%s' changed from required=true to required=false", endpointName, fieldName),
				isBreaking: false,
			})
		}

		if !oldField.Required && newField.Required {
			changes = append(changes, FieldChange{
				message:    fmt.Sprintf("Endpoint '%s': field '%s' changed from required=false to required=true", endpointName, fieldName),
				isBreaking: true,
			})
		}

		if oldField.Type == "object" && newField.Type == "object" {
			nestedChanges := compareFields(oldField.Properties, newField.Properties, fmt.Sprintf("%s.%s", endpointName, fieldName))
			changes = append(changes, nestedChanges...)
		}
	}

	for fieldName, newField := range newSchema {
		if _, exists := oldSchema[fieldName]; !exists {
			if newField.Required {
				changes = append(changes, FieldChange{
					message:    fmt.Sprintf("Endpoint '%s': new required field '%s' added", endpointName, fieldName),
					isBreaking: true,
				})
			} else {
				changes = append(changes, FieldChange{
					message:    fmt.Sprintf("Endpoint '%s': new optional field '%s' added", endpointName, fieldName),
					isBreaking: false,
				})
			}
		}
	}

	return changes
}
