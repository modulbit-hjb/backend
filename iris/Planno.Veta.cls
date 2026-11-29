/// A sentence the patient sees on the tablet (approved by a nurse), with its
/// embedding. Planno.Otazky keeps one row per sentence and patient in step with
/// the plan the backend sends, and finds the closest one to a question.
/// Rows with Pacient = "_spatne" / "_oblasti" are fixed phrases (feeling unwell,
/// typical questions per area), see Planno.Otazky.
Class Planno.Veta Extends %Persistent [ SqlTableName = Veta ]
{

Property Pacient As %String(MAXLEN = 64) [ Required ];

/// Sentence id in the backend ("" for the backend's own safety sentence, then
/// the text decides).
Property Klic As %String(MAXLEN = 128);

/// Plan area (plan.Oblast in the backend), for the area's typical questions too.
Property Oblast As %String(MAXLEN = 32);

/// What was embedded.
Property Text As %String(MAXLEN = 2000) [ Required ];

Property Vec As %Library.Vector(DATATYPE = "FLOAT", LEN = 384) [ Required ];

Index PacientIdx On Pacient;

Storage Default
{
<Data name="VetaDefaultData">
<Value name="1">
<Value>%%CLASSNAME</Value>
</Value>
<Value name="2">
<Value>Pacient</Value>
</Value>
<Value name="3">
<Value>Klic</Value>
</Value>
<Value name="4">
<Value>Text</Value>
</Value>
<Value name="5">
<Value>Vec</Value>
</Value>
<Value name="6">
<Value>Oblast</Value>
</Value>
</Data>
<DataLocation>^Planno.VetaD</DataLocation>
<DefaultData>VetaDefaultData</DefaultData>
<IdLocation>^Planno.VetaD</IdLocation>
<IndexLocation>^Planno.VetaI</IndexLocation>
<StreamLocation>^Planno.VetaS</StreamLocation>
<Type>%Storage.Persistent</Type>
}

}
