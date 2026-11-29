package digest

import (
	"regexp"
	"strings"
)

var (
	decisionStatus       = regexp.MustCompile(`^(?:e )?(?:já )?(?:pronto|feito|recompilei|instalei|reprocessei|recompilad[oa]|instalad[oa]|reprocessad[oa]|sessão reprocessada|sessao reprocessada|done|rebuilt|recompiled|installed|deployed|reprocessed|session reprocessed)(?:\b|$)`)
	decisionCheck        = regexp.MustCompile(`^(?:(?:agora |por favor |só |apenas )?(?:pode |poderia |consegue |por favor )?(?:conferir|confira|checar|cheque|verificar|verifique|validar|valide)|(?:please |just )?(?:(?:can|could) you )?(?:check|verify|confirm|review))\b`)
	decisionInquiry      = regexp.MustCompile(`^(?:(?:continue |siga )?investig(?:ar|ue|ando)|(?:pode |poderia |consegue )?(?:analisar|analise|avaliar|avalie|investigar|diagnosticar)|(?:please )?(?:continue investigating|investigate|look into|analyze|assess))\b`)
	decisionConcern      = regexp.MustCompile(`^(?:mas |porém |porem |but |however )?(?:tem (?:um |o )?risco|há (?:um |o )?risco|existe (?:um |o )?risco|vejo (?:um |o )?risco|isso (?:pode (?:causar|gerar|levar a|acarretar|afetar|comprometer)|tem risco de)|me preocupa|tenho (?:uma |a )?preocupação|i am concerned|i'm concerned|my concern is|there is (?:a |the )?risk|this (?:could|might) (?:cause|lead to|affect|compromise))\b`)
	decisionConfirmation = regexp.MustCompile(`(?:^|[\s,.!;])(?:é isso mesmo|e isso mesmo|é isso|e isso|está correto|esta correto|isso está correto|isso esta correto|entendi certo|correto|right|is that right|is that correct|did i get that right)\s*\?+$`)
	decisionChange       = regexp.MustCompile(`(?:^| (?:e|and|mas|but) )(?:(?:mas |but )?(?:por favor |please )?(?:pode |poderia |can you |could you )?)?(?:implementar|implemente|implement|aplicar|aplique|apply|remover|remova|remove|tirar|tire|retirar|retire|manter|mantenha|keep|alterar|altere|change|adicionar|adicione|add|ajustar|ajuste|adjust|faça|faca|prossiga|proceed|habilitar|habilite|enable|desabilitar|desabilite|disable|use|usar|trocar|troque|verificar e corrigir|verify and fix|corrigir|corrija|fix)\b`)
)

// DecisionNonAcceptanceReason identifies citations that only discuss or report work.
// Mixed messages with an authorization still go through semantic review.
func (references EvidenceReferences) DecisionNonAcceptanceReason(ids string) string {
	reason := ""
	for _, field := range strings.Split(ids, ",") {
		message, ok := references.Resolve(strings.TrimSpace(field))
		if !ok {
			return ""
		}
		current := nonAuthorizingDecisionMessage(message)
		if current == "" {
			return ""
		}
		if reason == "" || current != "operational_message_is_not_acceptance" {
			reason = current
		}
	}
	return reason
}

func nonAuthorizingDecisionMessage(message string) string {
	if decisionConfirmation.MatchString(normalizedText(message)) {
		for _, clause := range decisionClauses(message) {
			if decisionChange.MatchString(normalizedText(clause)) {
				return ""
			}
		}
		return "confirmation_question_is_not_acceptance"
	}
	reason := ""
	for _, field := range decisionClauses(message) {
		clause := normalizedText(field)
		if decisionChange.MatchString(clause) {
			return ""
		}
		switch {
		case decisionInquiry.MatchString(clause), decisionConcern.MatchString(clause):
			reason = "discussion_is_not_acceptance"
		case decisionStatus.MatchString(clause), decisionCheck.MatchString(clause):
			if reason == "" {
				reason = "operational_message_is_not_acceptance"
			}
		default:
			switch clause {
			case "ok", "okay", "certo", "sim", "yes", "de acordo", "entendi", "i understand", "understood", "ok obrigado", "obrigado", "obrigada", "thanks":
			default:
				return ""
			}
		}
	}
	return reason
}

func decisionClauses(message string) []string {
	return strings.FieldsFunc(message, func(r rune) bool {
		return strings.ContainsRune(".!?\n,;", r)
	})
}

// ExactMixedDecisionDirective returns the literal directive in a mixed message
// only when it states the entire decision without relying on context.
func (references EvidenceReferences) ExactMixedDecisionDirective(id, decision string) string {
	message := references[id]
	if message.role != "USER" {
		return ""
	}
	var directive string
	operational := false
	for _, clause := range decisionClauses(message.text) {
		normalized := normalizedText(clause)
		if nonAuthorizingDecisionMessage(clause) != "" {
			operational = true
			continue
		}
		if !decisionChange.MatchString(normalized) {
			continue
		}
		for _, prefix := range []string{"mas ", "but ", "por favor ", "please ", "pode ", "poderia ", "can you ", "could you "} {
			normalized = strings.TrimPrefix(normalized, prefix)
		}
		if normalized == normalizedText(decision) {
			directive = strings.TrimSpace(clause)
		}
	}
	if operational {
		return directive
	}
	return ""
}
