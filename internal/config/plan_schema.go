package config

import "sync"

const experimentAndPlanDefsJSON = `{
  "identifier": { "type": "string", "pattern": "^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$" },
  "label": { "type": "string", "minLength": 1 },
  "hash": { "type": "string", "pattern": "^[a-f0-9]{64}$" },
  "revision": { "type": "string", "pattern": "^(?:[0-9a-f]{40}|[0-9a-f]{64})$" },
  "nat": { "type": "integer", "minimum": 0 },
  "pos": { "type": "integer", "minimum": 1 },
  "seconds": { "type": "number", "exclusiveMinimum": 0 },
  "reference": {
    "type": "object",
    "properties": { "path": { "$ref": "#/$defs/label" }, "sha256": { "$ref": "#/$defs/hash" } },
    "required": ["path", "sha256"],
    "additionalProperties": false
  },
  "versions": {
    "type": "object",
    "properties": {
      "measurement": { "$ref": "#/$defs/label" },
      "scoring": { "$ref": "#/$defs/label" },
      "comparison": { "$ref": "#/$defs/label" }
    },
    "required": ["measurement", "scoring", "comparison"],
    "additionalProperties": false
  },
  "lineage": {
    "type": "object",
    "properties": {
      "definition": { "type": "string", "enum": ["declared_quantization_lineage.v1"] },
      "base_repo": { "$ref": "#/$defs/label" },
      "base_revision": { "$ref": "#/$defs/revision" },
      "base_artifacts": {
        "type": "array",
        "minItems": 1,
        "items": {
          "type": "object",
          "properties": { "name": { "$ref": "#/$defs/label" }, "sha256": { "$ref": "#/$defs/hash" } },
          "required": ["name", "sha256"],
          "additionalProperties": false
        }
      },
      "tokenizer_sha256": { "$ref": "#/$defs/hash" },
      "conversion_tool_sha256": { "$ref": "#/$defs/hash" },
      "conversion_recipe_sha256": { "$ref": "#/$defs/hash" },
      "quantization_tool_sha256": { "$ref": "#/$defs/hash" },
      "quantization_recipe_sha256": { "$ref": "#/$defs/hash" },
      "output_sha256": { "$ref": "#/$defs/hash" },
      "packing": { "$ref": "#/$defs/label" }
    },
    "required": [
      "definition", "base_repo", "base_revision", "base_artifacts", "tokenizer_sha256",
      "conversion_tool_sha256", "conversion_recipe_sha256", "quantization_tool_sha256",
      "quantization_recipe_sha256", "output_sha256", "packing"
    ],
    "additionalProperties": false
  },
  "raw_record": {
    "type": "object",
    "properties": {
      "sha256": { "$ref": "#/$defs/hash" },
      "text": { "type": "string", "minLength": 1, "maxLength": 1000000 }
    },
    "required": ["sha256", "text"],
    "additionalProperties": false
  },
  "records": {
    "type": "object",
    "properties": {
      "conversion": { "$ref": "#/$defs/raw_record" },
      "quantization": { "$ref": "#/$defs/raw_record" }
    },
    "required": ["conversion", "quantization"],
    "additionalProperties": false
  },
  "workload": {
    "type": "object",
    "properties": {
      "workload_id": { "$ref": "#/$defs/identifier" },
      "purpose": { "type": "string", "enum": ["quality", "performance", "position", "stability"] },
      "config": { "$ref": "#/$defs/reference" },
      "bundle": { "$ref": "#/$defs/reference" },
      "protocol": {
        "oneOf": [
          {
            "type": "object",
            "properties": {
              "kind": { "type": "string", "enum": ["fixed"] },
              "case_ids": { "type": "array", "items": { "$ref": "#/$defs/identifier" }, "minItems": 1 }
            },
            "required": ["kind", "case_ids"],
            "additionalProperties": false
          },
          {
            "type": "object",
            "properties": {
              "kind": { "type": "string", "enum": ["duration"] },
              "case_ids": { "type": "array", "items": { "$ref": "#/$defs/identifier" }, "minItems": 1 },
              "duration_seconds": { "$ref": "#/$defs/seconds" },
              "max_requests": { "$ref": "#/$defs/pos" },
              "window_seconds": { "$ref": "#/$defs/seconds" },
              "min_completed_per_case_per_window": { "$ref": "#/$defs/pos" },
              "drain_timeout_seconds": { "$ref": "#/$defs/seconds" }
            },
            "required": [
              "kind", "case_ids", "duration_seconds", "max_requests",
              "window_seconds", "min_completed_per_case_per_window", "drain_timeout_seconds"
            ],
            "additionalProperties": false
          }
        ]
      },
      "repeats": { "$ref": "#/$defs/pos" },
      "timeout_seconds": { "$ref": "#/$defs/seconds" },
      "overhead_budget_seconds": { "type": "number", "minimum": 0 },
      "input_target_tokens": { "anyOf": [{ "$ref": "#/$defs/pos" }, { "type": "null" }] },
      "output_budget_tokens": { "$ref": "#/$defs/pos" },
      "input_tolerance_tokens": { "$ref": "#/$defs/nat" },
      "output_mode": { "type": "string", "enum": ["strict_fixed_length"] },
      "cache_protocol": { "type": "string", "enum": ["prism_prefix_reuse.v1"] },
      "model_lineage": { "$ref": "#/$defs/lineage" },
      "model_lineage_records": { "$ref": "#/$defs/records" },
      "repeat_case_orders": {
        "type": "array",
        "minItems": 1,
        "items": { "type": "array", "minItems": 1, "items": { "$ref": "#/$defs/identifier" } }
      },
      "position_cases": {
        "type": "array",
        "minItems": 1,
        "items": {
          "type": "object",
          "properties": {
            "case_id": { "$ref": "#/$defs/identifier" },
            "family_id": { "$ref": "#/$defs/identifier" },
            "task_kind": { "type": "string", "enum": ["retrieval", "dual_evidence"] },
            "prompt_sha256": { "$ref": "#/$defs/hash" },
            "body_start": { "$ref": "#/$defs/nat" },
            "body_end": { "$ref": "#/$defs/pos" },
            "evidence_spans": {
              "type": "array",
              "minItems": 1,
              "items": {
                "type": "object",
                "properties": {
                  "start": { "$ref": "#/$defs/nat" },
                  "end": { "$ref": "#/$defs/pos" },
                  "sha256": { "$ref": "#/$defs/hash" }
                },
                "required": ["start", "end", "sha256"],
                "additionalProperties": false
              }
            }
          },
          "required": ["case_id", "family_id", "task_kind", "prompt_sha256", "body_start", "body_end", "evidence_spans"],
          "additionalProperties": false
        }
      }
    },
    "required": [
      "workload_id", "purpose", "config", "bundle", "protocol", "repeats",
      "timeout_seconds", "overhead_budget_seconds", "input_target_tokens", "output_budget_tokens"
    ],
    "additionalProperties": false
  },
  "experiment": {
    "type": "object",
    "properties": {
      "schema_version": { "type": "integer", "const": 3 },
      "experiment_id": { "$ref": "#/$defs/identifier" },
      "name": { "$ref": "#/$defs/label" },
      "definition_versions": { "$ref": "#/$defs/versions" },
      "execution": {
        "type": "object",
        "properties": {
          "concurrency": { "type": "integer", "const": 1 },
          "automatic_retries": { "type": "integer", "const": 0 },
          "order": { "type": "string", "enum": ["fixed", "seeded"] },
          "seed": { "anyOf": [{ "$ref": "#/$defs/nat" }, { "type": "null" }] },
          "service_transition": { "type": "string", "enum": ["operator_verified"] }
        },
        "required": ["concurrency", "automatic_retries", "order", "seed", "service_transition"],
        "additionalProperties": false
      },
      "comparison": {
        "type": "object",
        "properties": {
          "mode": { "type": "string", "enum": ["model", "config", "side-by-side", "engine"] },
          "factor": { "anyOf": [{ "$ref": "#/$defs/label" }, { "type": "null" }] }
        },
        "required": ["mode", "factor"],
        "additionalProperties": false
      },
      "budget": {
        "type": "object",
        "properties": {
          "max_requests": { "$ref": "#/$defs/pos" },
          "max_wall_seconds": { "$ref": "#/$defs/seconds" },
          "min_disk_bytes": { "$ref": "#/$defs/pos" },
          "min_available_memory_bytes": { "$ref": "#/$defs/pos" }
        },
        "required": ["max_requests", "max_wall_seconds", "min_disk_bytes", "min_available_memory_bytes"],
        "additionalProperties": false
      },
      "workloads": { "type": "array", "minItems": 1, "items": { "$ref": "#/$defs/workload" } },
      "profile": { "type": "string", "enum": ["context-speed.v1"] },
      "environment_admission": {
        "type": "object",
        "properties": {
          "definition": { "type": "string", "enum": ["environment-admission.v2"] },
          "required_fields": {
            "type": "array",
            "uniqueItems": true,
            "items": { "type": "string", "enum": ["ac_online", "profile", "governor", "epp", "macos_power_policy"] }
          }
        },
        "required": ["definition", "required_fields"],
        "additionalProperties": false
      },
      "performance_environment": {
        "type": "object",
        "properties": {
          "max_external_cpu_percent": { "type": "number", "minimum": 0, "maximum": 100 },
          "max_external_interval_seconds": { "type": "number", "minimum": 0.1, "maximum": 60 }
        },
        "required": ["max_external_cpu_percent", "max_external_interval_seconds"],
        "additionalProperties": false
      },
      "capacity_stop": { "type": "string", "enum": ["first_failed_request"] },
      "goodput_thresholds": {
        "type": "object",
        "properties": {
          "quality_state": { "type": "string", "enum": ["pass"] },
          "e2e_latency_ms_max": { "type": "number", "exclusiveMinimum": 0 }
        },
        "required": ["quality_state", "e2e_latency_ms_max"],
        "additionalProperties": false
      },
      "resource_comparison": {
        "type": "object",
        "properties": {
          "min_coverage_ratio": { "type": "number", "exclusiveMinimum": 0, "maximum": 1 },
          "max_window_offset_difference": { "type": "number", "minimum": 0, "maximum": 1 },
          "max_sample_gap_intervals": { "type": "number", "minimum": 1, "maximum": 10 },
          "min_baseline_samples": { "type": "integer", "minimum": 2 }
        },
        "required": ["min_coverage_ratio", "max_window_offset_difference", "max_sample_gap_intervals", "min_baseline_samples"],
        "additionalProperties": false
      },
      "safety": {
        "type": "object",
        "properties": {
          "interval_seconds": { "type": "number", "minimum": 0.1, "maximum": 60 },
          "max_external_cpu_percent": { "anyOf": [{ "type": "number", "minimum": 0, "maximum": 100 }, { "type": "null" }] },
          "check_environment": { "type": "boolean" },
          "intel_pstate_no_turbo": { "type": "integer", "enum": [0, 1] }
        },
        "required": ["interval_seconds", "max_external_cpu_percent", "check_environment"],
        "additionalProperties": false
      }
    },
    "required": ["schema_version", "experiment_id", "name", "definition_versions", "execution", "comparison", "budget", "workloads"],
    "additionalProperties": false
  },
  "trial": {
    "type": "object",
    "properties": {
      "trial_id": { "$ref": "#/$defs/identifier" },
      "workload_id": { "$ref": "#/$defs/identifier" },
      "repeat_index": { "$ref": "#/$defs/nat" },
      "case_order": { "type": "array", "minItems": 1, "items": { "$ref": "#/$defs/identifier" } },
      "request_limit": { "$ref": "#/$defs/pos" },
      "request_budget_seconds": { "$ref": "#/$defs/seconds" },
      "total_budget_seconds": { "$ref": "#/$defs/seconds" },
      "requires_service_handoff": { "type": "boolean" }
    },
    "required": [
      "trial_id", "workload_id", "repeat_index", "case_order",
      "request_limit", "request_budget_seconds", "total_budget_seconds", "requires_service_handoff"
    ],
    "additionalProperties": false
  }
}`

const experimentSchemaJSON = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "$id": "urn:inferyard:schema:experiment",
  "$defs": ` + experimentAndPlanDefsJSON + `,
  "$ref": "#/$defs/experiment"
}`

const planSchemaJSON = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "$id": "urn:inferyard:schema:plan",
  "$defs": ` + experimentAndPlanDefsJSON + `,
  "type": "object",
  "properties": {
    "schema_version": { "type": "integer", "const": 3 },
    "plan_sha256": { "$ref": "#/$defs/hash" },
    "experiment": { "$ref": "#/$defs/experiment" },
    "runtime_bindings": {
      "type": "array",
      "minItems": 0,
      "items": {
        "type": "object",
        "properties": {
          "workload_id": { "$ref": "#/$defs/identifier" },
          "source_directory": { "$ref": "#/$defs/label" },
          "config": { "$ref": "#/$defs/reference" }
        },
        "required": ["workload_id", "source_directory", "config"],
        "additionalProperties": false
      }
    },
    "trials": { "type": "array", "minItems": 1, "items": { "$ref": "#/$defs/trial" } },
    "request_limit": { "$ref": "#/$defs/pos" },
    "request_budget_seconds": { "$ref": "#/$defs/seconds" },
    "total_budget_seconds": { "$ref": "#/$defs/seconds" },
    "limitations": { "type": "array", "items": { "$ref": "#/$defs/label" }, "minItems": 0 }
  },
  "required": [
    "schema_version", "plan_sha256", "experiment", "runtime_bindings",
    "trials", "request_limit", "request_budget_seconds", "total_budget_seconds", "limitations"
  ],
  "additionalProperties": false
}`

var (
	planSchemasOnce    sync.Once
	experimentCompiled compiledBranch
	planCompiled       compiledBranch
	planSchemasErr     error
)

func loadPlanSchemas() error {
	planSchemasOnce.Do(func() {
		experimentCompiled, planSchemasErr = compileInlineSchema("urn:inferyard:schema:experiment", experimentSchemaJSON)
		if planSchemasErr != nil {
			return
		}
		planCompiled, planSchemasErr = compileInlineSchema("urn:inferyard:schema:plan", planSchemaJSON)
	})
	return planSchemasErr
}
