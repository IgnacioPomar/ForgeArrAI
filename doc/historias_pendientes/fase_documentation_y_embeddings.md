# Fase `documentation`, embeddings y expediente documental

Cubre H12, H13 y H15 de [`../auditoria_pendientes.md`](../auditoria_pendientes.md).

## Problema

- `internal/workflow/definition.go` declara el tipo de fase `documentation`, pero ningún flujo la usa y no hay código que la ejecute. El diseño habla de un `manual_impact` (`doc/mvp_servidor_flujos_y_persistencia.md`).
- `knowledge_embeddings` y pgvector se citan en la documentación (`doc/stack_tecnologico…md`, `nextCoddingSteps.md`) pero no hay tabla, extensión ni código.
- El expediente documental en Git por feature quedó sin equivalente al retirar el modelo feature; hoy la fuente de verdad son las tablas.

## Alcance

1. Definir qué hace la fase `documentation`: entradas (cambios de la tarea), salida (impacto en el manual, documento actualizado) y revisión humana.
2. Incluirla en al menos un flujo y ejecutarla con el circuito existente.
3. Decidir si se necesita recuperación semántica: migración con pgvector, ingesta de documentos y consulta.
4. Decidir si el expediente se vuelve a escribir en Git y con qué contenido.

## Dependencias

- Extensión pgvector disponible en la imagen de Postgres (si se hace el punto 3).
- Elección de modelo de embeddings.
- Posible relación con `integracion_forgejo_ci.md` para publicar documentación en un PR.

## Criterios de aceptación

- Existe un flujo con fase `documentation` que se ejecuta de principio a fin en tests del circuito.
- La fase produce un artefacto verificable (cambio de manual o informe de «sin impacto») y deja evidencia en la tarea.
- Si se adopta la recuperación, hay migración reversible, ingesta idempotente y un test de consulta; si no, se elimina la mención de `knowledge_embeddings` en la documentación.
- Ninguna decisión de ejecución pasa al LLM: la decisión de ejecutar la fase la toma el flujo.

## Preguntas abiertas

- ¿Es la fase obligatoria o depende del impacto en el manual?
- ¿Dónde vive el manual y quién lo aprueba?
- ¿Se justifica pgvector ahora o basta búsqueda textual?
- ¿Se recupera el expediente en Git o se declara definitivamente sustituido por las tablas?
