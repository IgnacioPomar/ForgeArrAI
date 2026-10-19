# Verificación del flujo de integración: matriz de escenarios

Cada escenario del flujo de integración de una idea (preparar → gate → resolutor → publicar, con `stale` cuando el destino se mueve), de las unidades de corrección bajo la política de selección, del bloqueo de publicación y del prompt del resolutor, con el test que lo cubre. Los tests de extremo a extremo añadidos con esta matriz, y varios de los de las unidades anteriores, llevan en un comentario el ID de su escenario (`grep -rn "F3.manual" internal`); otros tests anteriores que la matriz cita por su nombre no lo llevan, así que la fuente de verdad es esta tabla y no el `grep`.

Los tests de extremo a extremo (`E2E`) están en `internal/runner/idea_e2e_test.go`: repositorios temporales, el circuito del servidor y un runner reales, con un Claude simulado (`testdata/fake-claude-idea.sh`, `testdata/fake-resolver.sh`). Los de «circuito» están en `internal/circuit`, los de «planning» en `internal/planning`, y los de «runner» (acciones sueltas sobre un repositorio) en `internal/runner`.

## Invariante

Toda operación con un merge resuelto (padres exactamente `target_tip` e `idea_tip`, sin marcadores ni rutas sin fusionar) tiene una acción humana hacia `integrated`: aceptar el intento, adoptar una resolución manual, integrar con un motivo (y `acknowledge_failing_tests` si hay pruebas en rojo) o reintentar la publicación bloqueada. La única excepción es `stale`, cuya acción es preparar de nuevo. Las filas F3.* y F2.Q lo comprueban en cada pausa y en cada fallo con candidata.

## Matriz

| ID | Escenario | Tests que lo cubren | Estado |
|---|---|---|---|
| F1.1 | La base de la rama es igual al destino: se publica sin merge | runner `TestPrepareWithoutChangesLeavesNoCandidate`; E2E `TestIdeaFromUnitsToACleanLocalCopyEndToEnd` | cubierto |
| F1.2 | Merge limpio → gate → publicar | runner `TestPrepareMergesTheIdeaIntoACandidateOfTwoParents`; E2E `TestIdeaFromUnitsToACleanLocalCopyEndToEnd`, `TestIntegrationOnATargetThatMovedRunsTheTestsAgain` | cubierto |
| F2.ok | Gate en verde → publicar | E2E `TestIdeaFromUnitsToACleanLocalCopyEndToEnd` | cubierto |
| F2.Q | Merge limpio con el gate en rojo → la persona corrige (`fix-N`) o integra con override | corrección: E2E `TestCorrectionUnitEndToEnd`; override: E2E `TestACleanMergeWithTheGateRedIsIntegratedWithAnOverrideEndToEnd` | cubierto |
| F3.R | Conflictos → resolutor → candidata → gate → publicar | E2E `TestIntegrationWithAConflictIsResolvedEndToEnd` | cubierto |
| F3.pause | Pausa del resolutor (presupuesto, binario, pregunta, hallazgos, sin revisión) con una acción humana disponible | circuito `TestEveryPauseOfAResolutionHasAHumanAction`, `TestEveryPauseAcceptsAManualResolution`; E2E `TestAcceptingAnEarlierAttemptRunsTheGateAndPublishesItEndToEnd` (sin revisión), `TestAcceptingARedResolutionIsIntegratedWithAnOverrideEndToEnd` (presupuesto) | cubierto |
| F3.accept | Aceptar un intento resuelto → gate → integrated | circuito `TestAPersonAcceptsTheLatestAttemptAndTheGateChecksIt`; planning `TestRenderMergeReportOfAnAcceptedResolution`; E2E `TestAcceptingAnEarlierAttemptRunsTheGateAndPublishesItEndToEnd`, `TestAcceptingARedResolutionIsIntegratedWithAnOverrideEndToEnd` | cubierto |
| F3.manual | Resolución manual empujada → verificada → gate → integrated; los commits con padres distintos o con marcadores se rechazan | runner `TestTheRunnerAdoptsAManualResolution`, `TestTheRunnerRejectsAManualResolutionThatDoesNotHold`; circuito `TestARejectedManualResolutionLeavesThePauseAsItWas`; E2E `TestAManualResolutionIsAdoptedAndIntegratedEndToEnd` (marcadores rechazados, luego adoptada) | cubierto |
| F3.R11 | Resolución con los tests en rojo → override con `acknowledge_failing_tests` → integrated | circuito `TestAnAcceptedAttemptWhoseTestsFailCanBeOverridden`, `TestAManualResolutionWhoseTestsFailCanBeOverridden`; E2E `TestAcceptingARedResolutionIsIntegratedWithAnOverrideEndToEnd` (override del circuito); el `acknowledge_failing_tests` lo exige planning: `TestOverrideOfACandidateWithFailingTestsNeedsAnAcknowledgement` (sin él, conflicto con el nombre de las pruebas; con él, el override llega al circuito). Ningún test recorre planning y el gate real a la vez: son dos mitades | cubierto |
| F3.record | El fallo «could not record» con una candidata verificada deja una acción humana | circuito `TestAResolutionThePlatformCannotRecordWaitsForAPerson` y los dos siguientes de `accept_attempt_test.go` | cubierto |
| F4.ok | El destino no se movió → avanza (CAS) → integrated | E2E `TestIdeaFromUnitsToACleanLocalCopyEndToEnd` | cubierto |
| F4.stale | El destino se movió → stale → preparar de nuevo → integrated | E2E `TestPublishingACandidateWhoseTargetMovedLeavesItAlone` (merge limpio), `TestAStaleResolvedCandidateIsPreparedAgainAndIntegratedEndToEnd` (con conflicto y resolutor) | cubierto |
| P1.fable | Corrección con Fable → rechazada | planning `TestCorrectionRefusesFableAndEffortsAboveHigh` | cubierto |
| P1.effort | Corrección con `xhigh`/`max` → rechazada | planning `TestCorrectionRefusesFableAndEffortsAboveHigh` | cubierto |
| P1.default | Corrección sin modelo ni esfuerzo → sonnet/medium con selección ready y presupuesto de banda | planning `TestCorrectionWithoutModelRunsOnSonnetMediumWithTheBudgetOfItsBand` y los de bandas y delegación de `correction_test.go`; circuito `TestCorrectionUnitIsPinnedToItsSelection` | cubierto |
| P1.nopolicy | Corrección sin política → legacy con tope que se hace cumplir | planning `TestCorrectionWithoutAPolicyIsLegacyWithAnEnforcedBudget`; circuito `TestCorrectionThatSpendsItsBudgetIsCut` (subtest «legacy with a budget»). La forma del snapshot la fija planning; el e2e de P1.cut usa una copia a mano de esa forma | cubierto |
| P1.cut | La corrección agota su presupuesto → se corta | circuito `TestCorrectionThatSpendsItsBudgetIsCut`; E2E `TestACorrectionThatSpendsItsBudgetIsCutEndToEnd` (runner + circuito con una copia a mano del snapshot legacy de planning, no pasa por `CreateCorrection`) | cubierto |
| P1.legacy | Un legacy antiguo sin `BudgetEnforce` → sin límites | circuito `TestCorrectionWithoutASelectionKeepsItsModelAndEffort`; `enforcement_internal_test.go` (sin `BudgetEnforce`: ni tope ni límite) | cubierto |
| P2.block | Un archivo sin seguimiento que colisiona → blocked con su nombre; el destino no se mueve | runner `TestAdvanceBranchIsBlockedByACollidingUntrackedFile` y el de archivo↔directorio | cubierto |
| P2.noblock | Un archivo sin seguimiento que no colisiona → no bloquea | runner `TestAdvanceBranchIgnoresAnUntrackedFileThatDoesNotCollide`; E2E `TestPublishingOverAnUntrackedFileIsBlockedUntilItIsCleanedEndToEnd` (`scratch.txt`) | cubierto |
| P2.retry | Bloqueado → se limpia → «Integrar» de nuevo → integrated | E2E `TestPublishingOverAnUntrackedFileIsBlockedUntilItIsCleanedEndToEnd`, `TestPublishingIntoADirtyTargetIsHeld` (cambios sin confirmar) | cubierto |
| P2.log | El log muestra `outcome=` en las publicaciones | runner `TestProgressFinishShowsThePublicationOutcome` | cubierto |
| P3.prompt | `conflict-resolver@2` publicada y por defecto; las tareas con @1 la conservan | registry `TestTheConflictResolverRole`; planning `TestTheConflictResolverPromptIsPinned` | cubierto |

## Fuera de alcance

- Diagnóstico de la culpa por un agente (Caso Q/R.1.1) y umbral de conflictos masivos: van en `split_suggestions`.
- Aviso previo a «Integrar» mediante una acción nueva del runner.
- Reutilizar resoluciones tras `stale`: el e2e de F4.stale comprueba que el resolutor vuelve a resolver sobre la nueva punta.

## Pendiente de la revisión de cobertura

La columna «Estado» refleja que cada fila tiene tests; la revisión de cobertura (`coverage_review`) la cierra contra `go test -coverprofile` y la lectura del código, y anota aquí lo que quede como deuda.
