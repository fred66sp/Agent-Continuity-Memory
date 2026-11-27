package aifops

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/fred66sp/agent-continuity-memory/internal/memory"
	interaction "github.com/fred66sp/agent-interaction-forms"
)

const (
	fieldResource = "resource"
	fieldID       = "id"
	fieldStatus   = "status"
	fieldAfter    = "after"

	inspectMaxLimit = 200
)

var (
	inspectResources = []string{
		"sessions", "session", "observations", "observation",
		"decisions", "decision", "preferences", "preference",
		"checkpoints", "checkpoint", "confidence_history",
	}
	correctResources  = []string{"observation", "decision"}
	retireResources   = []string{"observation", "decision", "preference"}
	lifecycleStatuses = []string{"active", "superseded", "obsolete", "needs_review"}
	sessionStatuses   = []string{"open", "closed", "abandoned"}
	inspectApplicable = map[string]map[string]bool{
		"sessions":           {fieldStatus: true, fieldLimit: true, fieldAfter: true},
		"session":            {fieldID: true},
		"observations":       {fieldStatus: true, fieldSession: true, fieldLimit: true, fieldAfter: true},
		"observation":        {fieldID: true},
		"decisions":          {fieldStatus: true, fieldTopic: true, fieldLimit: true, fieldAfter: true},
		"decision":           {fieldID: true},
		"preferences":        {fieldStatus: true, fieldLimit: true, fieldAfter: true},
		"preference":         {fieldID: true},
		"checkpoints":        {fieldSession: true, fieldStatus: true, fieldLimit: true, fieldAfter: true},
		"checkpoint":         {fieldID: true},
		"confidence_history": {fieldID: true, fieldLimit: true, fieldAfter: true},
	}
)

// inspectOperation reads sessions, memories, decisions, preferences and
// checkpoints without opening an ACM session: administration is a query, not a
// capture, so it cannot invent provenance.
func inspectOperation(ctx context.Context, store *memory.Store) *interaction.Operation {
	return &interaction.Operation{
		ID: "inspect",
		Description: "Consulta sesiones, recuerdos, decisiones, preferencias, checkpoints y " +
			"el historial de certeza sin abrir una sesión. Los listados se paginan: copia " +
			"el next devuelto en after para pedir la página siguiente.",
		Fields: []interaction.Field{
			{
				Name: fieldResource, Required: true, Type: textType,
				Allowed:     inspectResources,
				Description: "sessions|session, observations|observation, decisions|decision, preferences|preference, checkpoints|checkpoint, confidence_history",
			},
			optionalText(fieldID, "el identificador de la fila; obligatorio para los recursos en singular y para confidence_history"),
			optionalText(fieldStatus, "filtra por estado; los valores válidos dependen del recurso"),
			optionalText(fieldSession, "filtra por sesión; se usa en observations y checkpoints"),
			optionalText(fieldTopic, "filtra las decisiones por tema"),
			limitField("entero entre 1 y 200; por defecto 20"),
			optionalText(fieldAfter, "copia aquí el next de la respuesta anterior; no lo construyas ni lo sustituyas por un id"),
		},
		Execute: func(input map[string]json.RawMessage) (json.RawMessage, error) {
			resource := textOf(input, fieldResource)
			if err := validateInspect(input, resource); err != nil {
				return nil, err
			}
			limit := limitOf(input)
			after := textOf(input, fieldAfter)
			switch resource {
			case "sessions":
				page, err := store.ListSessions(ctx, textOf(input, fieldStatus), limit, after)
				if err != nil {
					return nil, classify(err)
				}
				return inspectOutcome(resource, len(page.Items), page.Items, page.Next)
			case "session":
				item, err := store.GetSession(ctx, textOf(input, fieldID))
				if err != nil {
					return nil, classify(err)
				}
				return inspectOutcome(resource, 1, []memory.SessionInfo{item}, "")
			case "observations":
				page, err := store.ListObservations(ctx, textOf(input, fieldStatus),
					textOf(input, fieldSession), limit, after)
				if err != nil {
					return nil, classify(err)
				}
				return inspectOutcome(resource, len(page.Items), page.Items, page.Next)
			case "observation":
				item, err := store.GetObservation(ctx, textOf(input, fieldID))
				if err != nil {
					return nil, classify(err)
				}
				return inspectOutcome(resource, 1, []memory.ObservationInfo{item}, "")
			case "decisions":
				page, err := store.ListDecisions(ctx, textOf(input, fieldStatus),
					textOf(input, fieldTopic), limit, after)
				if err != nil {
					return nil, classify(err)
				}
				return inspectOutcome(resource, len(page.Items), page.Items, page.Next)
			case "decision":
				item, err := store.GetDecision(ctx, textOf(input, fieldID))
				if err != nil {
					return nil, classify(err)
				}
				return inspectOutcome(resource, 1, []memory.ObservationInfo{item}, "")
			case "preferences":
				page, err := store.ListPreferences(ctx, textOf(input, fieldStatus), limit, after)
				if err != nil {
					return nil, classify(err)
				}
				return inspectOutcome(resource, len(page.Items), page.Items, page.Next)
			case "preference":
				item, err := store.GetPreference(ctx, textOf(input, fieldID))
				if err != nil {
					return nil, classify(err)
				}
				return inspectOutcome(resource, 1, []memory.PreferenceInfo{item}, "")
			case "checkpoints":
				page, err := store.ListCheckpoints(ctx, textOf(input, fieldSession),
					textOf(input, fieldStatus), limit, after)
				if err != nil {
					return nil, classify(err)
				}
				return inspectOutcome(resource, len(page.Items), page.Items, page.Next)
			case "checkpoint":
				item, err := store.GetCheckpoint(ctx, textOf(input, fieldID))
				if err != nil {
					return nil, classify(err)
				}
				return inspectOutcome(resource, 1, []memory.CheckpointInfo{item}, "")
			case "confidence_history":
				page, err := store.ListConfidenceHistory(ctx, textOf(input, fieldID), limit, after)
				if err != nil {
					return nil, classify(err)
				}
				return inspectOutcome(resource, len(page.Items), page.Items, page.Next)
			}
			return nil, interaction.InvalidError{Fields: map[string]string{
				fieldResource: "recurso desconocido"}}
		},
	}
}

// inspectAnswer is the uniform answer of an inspection: a resource, how many
// items the page returned, the items themselves and the continuation cursor.
// A singular query returns one item and no cursor.
type inspectAnswer struct {
	Resource string `json:"resource"`
	Count    int    `json:"count"`
	Items    any    `json:"items"`
	Next     string `json:"next,omitempty"`
}

func inspectOutcome(resource string, count int, items any, next string) (json.RawMessage, error) {
	return outcome(inspectAnswer{Resource: resource, Count: count, Items: items, Next: next})
}

// validateInspect rejects a filter that the chosen resource does not use and a
// status outside the vocabulary of that resource.
func validateInspect(input map[string]json.RawMessage, resource string) error {
	applicable := inspectApplicable[resource]
	invalid := map[string]string{}
	for _, name := range []string{fieldID, fieldStatus, fieldSession, fieldTopic,
		fieldLimit, fieldAfter} {
		if isNull(input[name]) {
			continue
		}
		if !applicable[name] {
			invalid[name] = "no se usa con resource=" + resource
		}
	}
	if len(invalid) > 0 {
		return interaction.InvalidError{Fields: invalid}
	}
	if status := textOf(input, fieldStatus); status != "" {
		allowed := lifecycleStatuses
		if resource == "sessions" {
			allowed = sessionStatuses
		}
		if !slices.Contains(allowed, status) {
			return interaction.InvalidError{Fields: map[string]string{
				fieldStatus: "valores permitidos: " + strings.Join(allowed, ", ")}}
		}
	}
	if applicable[fieldID] && strings.TrimSpace(textOf(input, fieldID)) == "" {
		// The library only builds input_needed from statically required fields,
		// and id is optional for the list resources. A singular query without it
		// is a usage error, like a missing session in a capture.
		return interaction.DomainError{
			Code:    "E_USAGE",
			Message: "resource=" + resource + " exige id",
		}
	}
	return nil
}

// correctOperation corrects a memory or supersedes a decision: it inserts the
// corrected copy and marks the previous row superseded in one batch, so the old
// content stays readable.
func correctOperation(ctx context.Context, store *memory.Store) *interaction.Operation {
	return &interaction.Operation{
		ID: "correct",
		Description: "Corrige un recuerdo o sustituye una decisión. Un cambio de contenido " +
			"inserta una copia y enlaza la anterior; un cambio solo de confidence " +
			"actualiza la fila y deja el historial. No abre una sesión.",
		Fields: []interaction.Field{
			{
				Name: fieldResource, Required: true, Type: textType,
				Allowed:     correctResources,
				Description: "observation corrige un recuerdo; decision sustituye una decisión",
			},
			requiredText(fieldID, "el identificador de la fila que se corrige o sustituye"),
			requiredText(fieldTitle, "el título corregido"),
			requiredText(fieldBody, "el cuerpo corregido; en una decisión, su enunciado"),
			optionalText(fieldTopic, "el tema; se conserva si falta"),
			optionalText(fieldRationale, "el motivo; se conserva si falta"),
			optionalText(fieldAlternatives, "las alternativas; se conservan si faltan"),
			optionalText(fieldConsequences, "las consecuencias; se conservan si faltan"),
			confidenceField(),
		},
		Execute: func(input map[string]json.RawMessage) (json.RawMessage, error) {
			resource := textOf(input, fieldResource)
			id := textOf(input, fieldID)
			change := memory.Observation{
				Title:        textOf(input, fieldTitle),
				Body:         textOf(input, fieldBody),
				Rationale:    textOf(input, fieldRationale),
				Alternatives: textOf(input, fieldAlternatives),
				Consequences: textOf(input, fieldConsequences),
				Topic:        textOf(input, fieldTopic),
				Confidence:   textOf(input, fieldConfidence),
			}
			var result, newID string
			var err error
			if resource == "decision" {
				result, newID, err = store.ReplaceDecision(ctx, id, change)
			} else {
				result, newID, err = store.ReplaceObservation(ctx, id, change)
			}
			if err != nil {
				return nil, classify(err)
			}
			answer := changeAnswer{Result: result, Resource: resource, ID: id}
			if result == "created" {
				answer.NewID = newID
			}
			return outcome(answer)
		},
	}
}

// deactivateOperation retires a memory or a preference, or revokes a decision,
// without deleting the row.
func deactivateOperation(ctx context.Context, store *memory.Store) *interaction.Operation {
	return &interaction.Operation{
		ID: "deactivate",
		Description: "Desactiva un recuerdo o una preferencia, o revoca una decisión, " +
			"sin borrar la fila. No abre una sesión.",
		Fields: []interaction.Field{
			{
				Name: fieldResource, Required: true, Type: textType,
				Allowed:     retireResources,
				Description: "observation desactiva un recuerdo; decision revoca una decisión; preference desactiva una preferencia",
			},
			requiredText(fieldID, "el identificador de la fila que se desactiva o revoca"),
		},
		Execute: func(input map[string]json.RawMessage) (json.RawMessage, error) {
			resource := textOf(input, fieldResource)
			id := textOf(input, fieldID)
			var result string
			var err error
			switch resource {
			case "observation":
				result, err = store.DeactivateObservation(ctx, id)
			case "decision":
				result, err = store.DeactivateDecision(ctx, id)
			case "preference":
				result, err = store.DeactivatePreference(ctx, id)
			}
			if err != nil {
				return nil, classify(err)
			}
			return outcome(changeAnswer{Result: result, Resource: resource, ID: id})
		},
	}
}

// changeAnswer is the minimal answer of a lifecycle change.
type changeAnswer struct {
	Result   string `json:"result"`
	Resource string `json:"resource"`
	ID       string `json:"id"`
	NewID    string `json:"new_id,omitempty"`
}

func limitField(description string) interaction.Field {
	return interaction.Field{
		Name: fieldLimit, Type: "number", Description: description,
		Validate: func(value any) (string, bool) {
			number, ok := value.(json.Number)
			if !ok {
				return description, false
			}
			limit, err := number.Int64()
			if err != nil || limit < 1 || limit > inspectMaxLimit {
				return description, false
			}
			return "", true
		},
	}
}

// limitOf reads the validated limit; zero means the core default.
func limitOf(input map[string]json.RawMessage) int {
	if isNull(input[fieldLimit]) {
		return 0
	}
	var number json.Number
	_ = json.Unmarshal(input[fieldLimit], &number) // the field validator guarantees a number
	parsed, err := number.Int64()
	if err != nil {
		return 0
	}
	return int(parsed)
}
