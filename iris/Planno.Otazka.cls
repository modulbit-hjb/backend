/// A question asked on a tablet and what it was matched to, so the ward can
/// see in SQL what patients ask and where the plan has no answer.
Class Planno.Otazka Extends %Persistent [ SqlTableName = Otazka ]
{

Property Pacient As %String(MAXLEN = 64) [ Required ];

Property Dotaz As %String(MAXLEN = 500) [ Required ];

/// "veta", "spatne" or "nevim".
Property Odpoved As %String(MAXLEN = 10);

Property Klic As %String(MAXLEN = 128);

Property Skore As %Double;

Property Kdy As %TimeStamp [ InitialExpression = {$ZDATETIME($ZTIMESTAMP, 3)} ];

Index PacientIdx On Pacient;

Storage Default
{
<Data name="OtazkaDefaultData">
<Value name="1">
<Value>%%CLASSNAME</Value>
</Value>
<Value name="2">
<Value>Pacient</Value>
</Value>
<Value name="3">
<Value>Dotaz</Value>
</Value>
<Value name="4">
<Value>Odpoved</Value>
</Value>
<Value name="5">
<Value>Klic</Value>
</Value>
<Value name="6">
<Value>Skore</Value>
</Value>
<Value name="7">
<Value>Kdy</Value>
</Value>
</Data>
<DataLocation>^Planno.OtazkaD</DataLocation>
<DefaultData>OtazkaDefaultData</DefaultData>
<IdLocation>^Planno.OtazkaD</IdLocation>
<IndexLocation>^Planno.OtazkaI</IndexLocation>
<StreamLocation>^Planno.OtazkaS</StreamLocation>
<Type>%Storage.Persistent</Type>
}

}
