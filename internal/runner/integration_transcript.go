package runner

import (
	"fmt"
	"strings"

	"dor/pkg/contracts"
)

// The actions of an integration operation run no agent, but the person still
// needs to see what the runner did: each one leaves its lines in the
// transcript of the operation, with the stream "runner".

func transcribePrepare(sink *eventSink, spec *contracts.IntegrationPrepareSpec, out contracts.IntegrationPrepareOutput, err error) {
	sink.Add("runner", fmt.Sprintf("integration_prepare %s: merge --no-ff de %s en %s", spec.OperationID, spec.StoryBranch, spec.Target))
	if err != nil {
		sink.Add("runner", "✖ la preparación falló: "+err.Error())
	} else {
		sink.Add("runner", integrationPrepareLine(spec, out))
	}
	details := []struct{ name, value string }{
		{"destino", out.TargetTip}, {"historia", out.StoryTip}, {"base común", out.MergeBase},
		{"candidata", out.Candidate}, {"árbol de la candidata", out.CandidateTree},
	}
	for _, d := range details {
		if d.value != "" {
			sink.Add("runner", fmt.Sprintf("  %s: %s", d.name, short(d.value)))
		}
	}
	if out.FastForward {
		sink.Add("runner", "  el destino es ancestro de la historia: avance rápido, sin commit de merge propio")
	}
	for _, c := range out.Conflicts {
		sink.Add("runner", fmt.Sprintf("  conflicto: %s (%s)", c.Path, c.Kind))
	}
	transcribeTail(sink, out.Diagnostics, out.Cleaned, out.Warnings)
}

func transcribePublish(sink *eventSink, spec *contracts.IntegrationPublishSpec, out contracts.IntegrationPublishOutput, err error) {
	sink.Add("runner", fmt.Sprintf("integration_publish %s: %s avanza a %s", spec.OperationID, spec.Target, short(spec.Candidate)))
	if err != nil {
		sink.Add("runner", "✖ la publicación falló: "+err.Error())
	} else {
		sink.Add("runner", integrationPublishLine(spec, out))
	}
	if out.AlreadyIntegrated {
		sink.Add("runner", "  el destino ya contenía la candidata: no se publica otra vez")
	}
	transcribeTail(sink, "", out.Cleaned, out.Warnings)
}

func transcribeCancel(sink *eventSink, spec *contracts.IntegrationCancelSpec, out contracts.IntegrationCancelOutput, err error) {
	sink.Add("runner", fmt.Sprintf("integration_cancel %s: se retira %s", spec.OperationID, spec.CandidateRef))
	if err != nil {
		sink.Add("runner", "✖ la cancelación falló: "+err.Error())
	} else {
		sink.Add("runner", integrationCancelLine(spec, out))
	}
	transcribeTail(sink, "", out.Cleaned, out.Warnings)
}

func transcribeTail(sink *eventSink, diagnostics string, cleaned, warnings []string) {
	for _, line := range strings.Split(strings.TrimSpace(diagnostics), "\n") {
		if line != "" {
			sink.Add("runner", "  "+line)
		}
	}
	for _, c := range cleaned {
		sink.Add("runner", "  retirado: "+c)
	}
	for _, w := range warnings {
		sink.Add("runner", "  aviso: "+w)
	}
}

func transcribeSync(sink *eventSink, spec *contracts.SyncTargetSpec, out contracts.SyncTargetOutput, err error) {
	sink.Add("runner", fmt.Sprintf("sync_target %s: merge de %s en %s", spec.OperationID, spec.Target, spec.StoryBranch))
	if err != nil {
		sink.Add("runner", "✖ la sincronización falló: "+err.Error())
	} else {
		sink.Add("runner", syncLine(spec, out))
	}
	for _, d := range []struct{ name, value string }{{"historia", out.StoryTip}, {"destino", out.TargetTip}, {"árbol", out.CandidateTree}} {
		if d.value != "" {
			sink.Add("runner", fmt.Sprintf("  %s: %s", d.name, short(d.value)))
		}
	}
	for _, c := range out.Conflicts {
		sink.Add("runner", fmt.Sprintf("  conflicto: %s (%s)", c.Path, c.Kind))
	}
	transcribeTail(sink, "", nil, out.Warnings)
}
