-- A capability template is an optional editor revision, not a condition for
-- publishing a model with a valid, source-bound price and execution contract.
DROP TRIGGER model_activation_requires_configuration ON public.model_activation_contracts;
