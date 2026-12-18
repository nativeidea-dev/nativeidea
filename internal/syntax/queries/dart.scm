; NativeIDEA local-binding query, Apache-2.0. See resources/licenses/nativeidea.
; Adapted to the bundled UserNobody14 Dart grammar. Method signatures and
; function bodies are siblings. Only body-local bindings are safe here.

(class_body
  (method_signature
    (function_signature name: (identifier) @local.definition.method)))
(class_body
  (declaration
    (initialized_identifier_list
      (initialized_identifier name: (identifier) @local.definition.field))))

(function_signature name: (identifier) @local.definition.function)
(formal_parameter name: (identifier) @local.definition.parameter)
(constructor_param (identifier) @local.definition.parameter)
(catch_parameters (identifier) @local.definition.var)
(initialized_variable_definition name: (identifier) @local.definition.var)
(initialized_identifier name: (identifier) @local.definition.var)
(static_final_declaration (identifier) @local.definition.var)
(variable_pattern name: (identifier) @local.definition.var)
(class_definition name: (identifier) @local.definition.type)
(enum_declaration name: (identifier) @local.definition.type)
(import_specification (identifier) @local.definition.import)

(identifier) @local.reference
(identifier_dollar_escaped) @local.reference

[
  (class_body)
  (function_body)
  (function_expression)
  (block)
  (if_statement)
  (for_statement)
  (while_statement)
  (try_statement)
  (catch_clause)
  (finally_clause)
  (switch_statement_case)
] @local.scope
