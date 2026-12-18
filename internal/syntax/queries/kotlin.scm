; NativeIDEA local-binding query, Apache-2.0. See resources/licenses/nativeidea.
; Adapted to the bundled fwcd Kotlin grammar. This grammar has unfielded
; simple_identifier/type_identifier names and statements in place of block.

(package_header (identifier) @local.definition.namespace)
(import_header (identifier) @local.definition.import)
(import_alias (type_identifier) @local.definition.import)

(class_body
  (function_declaration (simple_identifier) @local.definition.method))
(class_body
  (property_declaration
    (variable_declaration (simple_identifier) @local.definition.field)))
(class_parameter (simple_identifier) @local.definition.field)
(enum_entry (simple_identifier) @local.definition.field)

(function_declaration
  (simple_identifier) @local.definition.function
  (#set! definition.function.scope "parent"))
(parameter (simple_identifier) @local.definition.parameter)
(parameter_with_optional_type (simple_identifier) @local.definition.parameter)
(lambda_parameters
  (variable_declaration (simple_identifier) @local.definition.parameter))
(lambda_parameters
  (multi_variable_declaration
    (variable_declaration (simple_identifier) @local.definition.parameter)))
(catch_block (simple_identifier) @local.definition.var)
(variable_declaration (simple_identifier) @local.definition.var)

(class_declaration
  (type_identifier) @local.definition.type
  (#set! definition.type.scope "parent"))
(object_declaration
  (type_identifier) @local.definition.type
  (#set! definition.type.scope "parent"))
(type_alias
  (type_identifier) @local.definition.type
  (#set! definition.type.scope "parent"))

[
  (statements)
  (if_expression)
  (when_expression)
  (when_entry)
  (for_statement)
  (while_statement)
  (do_while_statement)
  (lambda_literal)
  (function_declaration)
  (anonymous_function)
  (primary_constructor)
  (secondary_constructor)
  (anonymous_initializer)
  (catch_block)
  (class_declaration)
  (object_declaration)
  (object_literal)
  (enum_class_body)
  (enum_entry)
  (class_body)
] @local.scope

(simple_identifier) @local.reference
(interpolated_identifier) @local.reference
