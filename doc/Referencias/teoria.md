ver siguiente video:

https://www.youtube.com/watch?v=pBANOHIhmFI


Robert C. Martin («Uncle Bob»)

| Orden | Agente | Pregunta que resuelve | Trabajo y entrega |
|---|---|---|---|
| **1** | **Especificador** — `specifier` | ¿Qué debe hacer el producto? | Aclara ambigüedades y escribe escenarios verificables en formato «Dado / Cuando / Entonces». También define los recorridos que QA comprobará desde la interfaz. La especificación pasa por aprobación humana. |
| **2** | **Programador** — `coder` | ¿Cómo hacemos que funcione? | Implementa lo aprobado mediante TDD: primero escribe pruebas unitarias y después el código necesario para superarlas. Prepara también el sistema que transforma los escenarios en pruebas de aceptación ejecutables. |
| **3** | **Limpiador** — `cleaner` | ¿Se entiende y se mantiene bien? | Mejora nombres, simplifica funciones, elimina duplicaciones y código muerto y revisa cobertura y complejidad. Conserva el comportamiento y deja las decisiones estructurales al arquitecto. |
| **4** | **Arquitecto** — `architect` | ¿Están bien separadas las responsabilidades? | Corrige límites entre módulos y dirección de dependencias. Separa las reglas del negocio de la interfaz, la base de datos y otros detalles externos. Añade comprobaciones arquitectónicas y pruebas de propiedades cuando aportan valor. |
| **5** | **Robustecedor** — `hardender`* | ¿Las pruebas detectarían una implementación incorrecta? | Ejecuta pruebas de mutación sobre código y escenarios: introduce pequeñas alteraciones deliberadas para comprobar si las pruebas las detectan. Refuerza las verificaciones débiles y revisa complejidad y duplicación. |
| **6** | **Verificador final** — `QA` | ¿Funciona realmente para el usuario? | Automatiza los recorridos definidos por el especificador y los ejecuta desde la interfaz. Revisa el conjunto de pruebas, reproduce fallos y hace correcciones mínimas. Si las especificaciones se contradicen, pide aclaración. |




1.- Spec
2.- ---> Humano acepta
3.- Programador usa TDD (Y Hex y DDD)
4.- Viene el limpiador (técnica CRAP) 
5.- Arquitecto (Adversario?)
6.- Mutators
7.- Verifica final


Testing, NMutation, Calidad, Revisión estructural
